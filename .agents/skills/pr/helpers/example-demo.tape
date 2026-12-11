# Example PR demo tape — copy and adapt per change.
# Contract: one `Output` line; the helper rewrites it to an absolute path
# outside the repo. Drive the real binary in an isolated profile.
# VHS note: `Type` types literally (a `\n` in the string is NOT Enter) —
# always follow typed commands with a separate `Enter`.
# NOTE: with PIG_TEST_FAUX=1 the TUI cannot answer free-text chat prompts
# (the faux classifier only matches scripted parity requests), so this demo
# drives provider-free UI paths: /hotkeys, /model, /quit. For a chat reply,
# point the tape at a loopback model like scripts/smoke-test-*-ui.py do.
Output demo.gif

Set Shell "bash"
Set FontSize 14
Set Width 1200
Set Height 720
Set Theme "Catppuccin Mocha"
Set TypingSpeed 25ms

Type "export PIG_HOME=$(mktemp -d) PI_HOME=$PIG_HOME PI_OFFLINE=1 PI_SKIP_VERSION_CHECK=1 PI_TELEMETRY=0 PIG_TEST_FAUX=1 TERM=xterm-256color"
Enter
Sleep 500ms
Type "alias os=$OMPIG_SLIM_BIN"
Enter
Sleep 300ms
Type "os --version"
Enter
Sleep 1s
Type "os -ne --model test-faux/model"
Enter
Sleep 4s
Type "/hotkeys"
Enter
Sleep 3s
Escape
Sleep 1s
Type "/model"
Enter
Sleep 3s
Escape
Sleep 1s
Type "/quit"
Enter
Sleep 2s
