"""Harbor installed-agent adapter for a locally built ompig-slim binary.

The adapter is intentionally outside the Go build. Harbor 0.27.x discovers it as
``benchmarks.arena.ompig_harbor_agent:OmpigSlimAgent`` when the repository root is
on ``PYTHONPATH``.
"""

import json
import shlex
from pathlib import Path
from typing import override

from pydantic import Field

from harbor.agents.agent_auth_resolution import ModelConnectionSpec, ProviderAccess
from harbor.agents.capabilities import AgentCapabilities
from harbor.agents.installed.base import BaseInstalledAgent, with_prompt_template
from harbor.agents.options import InstalledAgentOptions
from harbor.environments.base import BaseEnvironment
from harbor.models.agent.context import AgentContext
from harbor.models.model_api_format import ModelApiFormat

from benchmarks.arena.ompig_architecture import elf_machine, normalized_machine
from benchmarks.arena.ompig_events import summarize_events


class OmpigSlimOptions(InstalledAgentOptions):
    binary_path: str = Field(description="Host path to the ompig-slim binary to upload.")
    smoke_fixture_command_path: str | None = Field(
        default=None,
        description=(
            "Host path to one shell command used by the deterministic embedded "
            "smoke fixture. Never use this option for a measured run."
        ),
    )
    context_window: int = Field(default=200_000, ge=1)
    max_output_tokens: int = Field(default=32_768, ge=1)


class OmpigSlimAgent(BaseInstalledAgent):
    capabilities = AgentCapabilities(
        base_url=True,
        reasoning_effort=True,
        native_web_tools=True,
    )
    MODEL_CONNECTION = ModelConnectionSpec(
        base_url_destination_names={"default": None},
        agent_provider_access=ProviderAccess(api_key_candidate_names=["OPENAI_API_KEY", "DEVIN_API_KEY"]),
        supported_api_formats=[
            ModelApiFormat.OPENAI_CHAT_COMPLETIONS,
            ModelApiFormat.OPENAI_RESPONSES,
            ModelApiFormat.ANTHROPIC_MESSAGES,
        ],
    )
    options_model = OmpigSlimOptions
    options: OmpigSlimOptions

    _REMOTE_BINARY = "/tmp/ompig-slim"
    _PROFILE_DIR = "/tmp/ompig-profile"
    _HOME_DIR = "/tmp/ompig-home"
    _FIXTURE_SERVER = "/tmp/arena-fixture-server.py"
    _FIXTURE_COMMAND = "/tmp/arena-fixture-command.txt"
    _FIXTURE_PORT = 18081
    _EVENTS = "ompig-events.jsonl"
    _STDERR = "ompig-stderr.log"

    @staticmethod
    @override
    def name() -> str:
        return "ompig-slim"

    @classmethod
    @override
    def _parse_model_name_for_connection(
        cls, model_name: str, *, skip_model_parsing: bool = False
    ) -> tuple[str | None, str]:
        # ompig-slim has providers, such as devin and opencode-free, that LiteLLM
        # does not know. The adapter passes the native provider through unchanged.
        if skip_model_parsing:
            return None, model_name
        provider, separator, model_id = model_name.partition("/")
        if separator and provider and model_id:
            return provider, model_id
        return None, model_name

    @override
    def get_version_command(self) -> str | None:
        return f"{self._REMOTE_BINARY} --version"

    @override
    def parse_version(self, stdout: str) -> str:
        return stdout.strip().splitlines()[-1].strip()

    @override
    async def install(self, environment: BaseEnvironment) -> None:
        binary = Path(self.options.binary_path).expanduser()
        if not binary.is_file():
            raise FileNotFoundError(f"ompig-slim binary not found: {binary}")
        # Minimal task images often omit the system CA bundle; the static Go
        # binary cannot open provider HTTPS connections without it.
        await self.ensure_system_dependencies(environment, ("ca_certificates",))
        await environment.upload_file(binary, self._REMOTE_BINARY)
        await self.exec_as_root(
            environment,
            command=f"chmod 755 {shlex.quote(self._REMOTE_BINARY)}",
        )
        binary_machine = elf_machine(binary)
        container_machine = normalized_machine(
            (await self.exec_as_agent(environment, command="uname -m")).stdout or ""
        )
        if not container_machine:
            raise RuntimeError("could not determine the task container architecture with uname -m")
        if binary_machine and normalized_machine(binary_machine) != container_machine:
            raise RuntimeError(
                f"ompig-slim binary architecture {binary_machine} does not match the task "
                f"container architecture {container_machine}. Running a mismatched binary under "
                "user-mode emulation leaves its shell subprocesses architecture-incompatible."
            )
        if self.options.smoke_fixture_command_path:
            await self._start_smoke_fixture(environment)

    async def _start_smoke_fixture(self, environment: BaseEnvironment) -> None:
        command_path = Path(self.options.smoke_fixture_command_path or "").expanduser()
        if not command_path.is_file():
            raise FileNotFoundError(f"smoke fixture command not found: {command_path}")
        server_path = Path(__file__).with_name("fixture_server.py")
        await environment.upload_file(server_path, self._FIXTURE_SERVER)
        await environment.upload_file(command_path, self._FIXTURE_COMMAND)
        await self.exec_as_agent(
            environment,
            command=(
                f"nohup python3 {shlex.quote(self._FIXTURE_SERVER)} "
                ">/tmp/arena-fixture-server.log 2>&1 </dev/null & "
                "for i in 1 2 3 4 5; do python3 - <<'PY' >/dev/null 2>&1 && exit 0 || sleep 1\n"
                "import socket\n"
                f"socket.create_connection(('127.0.0.1', {self._FIXTURE_PORT}), timeout=1).close()\n"
                "PY\n"
                "done; exit 1"
            ),
            env={"ARENA_FIXTURE_PORT": str(self._FIXTURE_PORT)},
        )

    def _settings_json(self) -> str:
        return json.dumps({
            "quietStartup": True,
            "enableInstallTelemetry": False,
            "extensionsAutoUpgrade": False,
            "retry": {"waitForUsageReset": False, "maxDelayMs": 15000, "maxRetries": 2},
        }, indent=2) + "\n"

    def _models_json(self, model_id: str) -> str:
        api = {
            ModelApiFormat.OPENAI_RESPONSES: "openai-responses",
            ModelApiFormat.ANTHROPIC_MESSAGES: "anthropic-messages",
            ModelApiFormat.GOOGLE_GENERATE_CONTENT: "google-generative-ai",
            ModelApiFormat.BEDROCK_CONVERSE: "bedrock-converse-stream",
        }.get(self.model_connection.model_api_format, "openai-completions")
        config = {"providers": {"arena-custom": {
            "api": api,
            "baseUrl": self.model_connection.execution_base_url,
            "apiKey": "$OMPIG_ARENA_API_KEY",
            "models": [{
                "id": model_id,
                "name": model_id,
                "reasoning": self.options.reasoning_effort not in (None, "off"),
                "input": ["text"],
                "contextWindow": self.options.context_window,
                "maxTokens": self.options.max_output_tokens,
                "cost": {"input": 0, "output": 0, "cacheRead": 0, "cacheWrite": 0},
            }],
        }}}
        return json.dumps(config, indent=2) + "\n"

    def _devin_models_json(self, model_id: str) -> str:
        context_window = 262_144 if model_id == "swe-2-1" else self.options.context_window
        max_tokens = 65_536 if model_id == "swe-2-1" else self.options.max_output_tokens
        config = {"providers": {"devin": {
            "api": "devin-agent",
            "baseUrl": "https://server.codeium.com",
            "apiKey": "$OMPIG_DEVIN_API_KEY",
            "models": [{
                "id": model_id,
                "name": model_id,
                "reasoning": self.options.reasoning_effort not in (None, "off"),
                "input": ["text"],
                "contextWindow": context_window,
                "maxTokens": max_tokens,
                "cost": {"input": 0, "output": 0, "cacheRead": 0, "cacheWrite": 0},
            }],
        }}}
        return json.dumps(config, indent=2) + "\n"

    @override
    async def configure(self, environment: BaseEnvironment) -> None:
        await self.exec_as_agent(
            environment,
            command=(
                f"mkdir -p {shlex.quote(self._PROFILE_DIR)} {shlex.quote(self._HOME_DIR)} "
                f"&& chmod 700 {shlex.quote(self._PROFILE_DIR)} {shlex.quote(self._HOME_DIR)}"
            ),
        )
        await self._upload_config_text(
            environment,
            content=self._settings_json(),
            remote_path=f"{self._PROFILE_DIR}/settings.json",
            filename="settings.json",
        )
        if self.model_connection.execution_base_url:
            _provider, model_id = self._parse_model_name(self.model_name or "openai/model")
            await self._upload_config_text(
                environment,
                content=self._models_json(model_id),
                remote_path=f"{self._PROFILE_DIR}/models.json",
                filename="models.json",
            )
        elif self.model_name:
            provider, model_id = self._parse_model_name(self.model_name)
            if provider == "devin":
                await self._upload_config_text(
                    environment,
                    content=self._devin_models_json(model_id),
                    remote_path=f"{self._PROFILE_DIR}/models.json",
                    filename="models.json",
                )

    @with_prompt_template
    async def run(
        self,
        instruction: str,
        environment: BaseEnvironment,
        context: AgentContext,
    ) -> None:
        if not self.model_name:
            raise ValueError("ompig-slim requires --model provider/model")
        provider, model_id = self._parse_model_name(self.model_name)
        env = dict(self.model_connection.env)
        env.update({
            "HOME": self._HOME_DIR,
            "XDG_CONFIG_HOME": f"{self._HOME_DIR}/config",
            "XDG_CACHE_HOME": f"{self._HOME_DIR}/cache",
            "PI_CODING_AGENT_DIR": self._PROFILE_DIR,
            "PIG_CODING_AGENT_DIR": self._PROFILE_DIR,
            "OMPIG_SLIM_CODING_AGENT_DIR": self._PROFILE_DIR,
            "OMP_CODING_AGENT_DIR": self._PROFILE_DIR,
            "PI_SKIP_VERSION_CHECK": "1",
            "PI_TELEMETRY": "0",
            "NO_COLOR": "1",
            "OMPIG_ARENA_INSTRUCTION": instruction,
        })
        if self.model_connection.execution_base_url:
            provider = "arena-custom"
            env["OMPIG_ARENA_API_KEY"] = self.model_connection.api_key or "arena-local-fixture"
            env["PI_OFFLINE"] = "1"
            env["PIG_OFFLINE"] = "1"
        elif provider == "devin" and self.model_connection.api_key:
            env["OMPIG_DEVIN_API_KEY"] = self.model_connection.api_key

        web_flags = "--exclude-tools web_search " if self.options and self.options.disable_web_search else ""
        thinking = f"--thinking {shlex.quote(self.options.reasoning_effort)} " if self.options and self.options.reasoning_effort else ""
        provider_flags = f"--provider {shlex.quote(provider)} " if provider else ""
        events_path = self.environment_logs_dir / self._EVENTS
        stderr_path = self.environment_logs_dir / self._STDERR
        await self.exec_as_agent(environment, command=f"mkdir -p {shlex.quote(str(self.environment_logs_dir))}")
        await self.exec_as_agent(
            environment,
            command=(
                "printf '%s' \"$OMPIG_ARENA_INSTRUCTION\" | "
                f"{shlex.quote(self._REMOTE_BINARY)} --mode json --no-session "
                "--no-context-files --no-skills --no-prompt-templates --no-themes --no-extensions --no-mcp "
                f"{web_flags}{thinking}{provider_flags}--model {shlex.quote(model_id)} "
                f"> {shlex.quote(str(events_path))} 2> {shlex.quote(str(stderr_path))}"
            ),
            env=env,
        )

    @override
    def populate_context_post_run(self, context: AgentContext) -> None:
        path = self.logs_dir / self._EVENTS
        try:
            lines = path.read_text(errors="replace").splitlines()
        except OSError:
            return
        summary = summarize_events(lines)
        context.n_input_tokens = summary["input_tokens"]
        context.n_output_tokens = summary["output_tokens"]
        context.n_cache_tokens = summary["cache_tokens"]
        context.cost_usd = summary["cost_usd"]
        context.metadata = {"ompig_slim": {
            "final_stop_reason": summary["final_stop_reason"],
            "final_error_message": summary["final_error_message"],
        }}
