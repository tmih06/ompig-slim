package subprocess

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/agent"
)

func TestSessionIdentityGettersUseExecutingToolSession(t *testing.T) {
	hostEnd, extEnd := net.Pipe()
	defer hostEnd.Close()
	defer extEnd.Close()
	conn := NewConn("extension", hostEnd)
	conn.pendingMu.Lock()
	conn.toolRequests["tool-request"] = toolRequestSession{ID: "child-session", File: "/tmp/child.jsonl"}
	conn.pendingMu.Unlock()

	bridge := &UIBridge{}
	actions := &HostCallbacks{
		GetSessionID:   func() string { return "root-session" },
		GetSessionFile: func() string { return "/tmp/root.jsonl" },
	}

	idResult, err := bridge.handleGetSessionID(actions, conn, "tool-request")
	if err != nil {
		t.Fatal(err)
	}
	var idPayload map[string]string
	if err := json.Unmarshal(idResult.Result, &idPayload); err != nil {
		t.Fatal(err)
	}
	if got := idPayload["sessionId"]; got != "child-session" {
		t.Fatalf("tool session id = %q, want child-session", got)
	}

	fileResult, err := bridge.handleGetSessionFile(actions, conn, "tool-request")
	if err != nil {
		t.Fatal(err)
	}
	var filePayload map[string]string
	if err := json.Unmarshal(fileResult.Result, &filePayload); err != nil {
		t.Fatal(err)
	}
	if got := filePayload["sessionFile"]; got != "/tmp/child.jsonl" {
		t.Fatalf("tool session file = %q, want /tmp/child.jsonl", got)
	}

	idResult, err = bridge.handleGetSessionID(actions, conn, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(idResult.Result, &idPayload); err != nil {
		t.Fatal(err)
	}
	if got := idPayload["sessionId"]; got != "root-session" {
		t.Fatalf("non-tool session id = %q, want root-session", got)
	}
}

func TestToolExecutePropagatesExecutingSessionIdentity(t *testing.T) {
	hostEnd, extEnd := net.Pipe()
	defer hostEnd.Close()
	defer extEnd.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	conn := NewConn("extension", hostEnd)
	conn.Start(ctx)
	go func() {
		for env := range conn.Incoming() {
			if env.barrier != nil {
				env.barrier.release()
			}
		}
	}()

	host := &Host{}
	execute := host.toolExecuteFunc("create_note", toolTarget{connection: func() *Conn { return conn }})
	toolCtx := agent.WithToolEnvironment(context.Background(), agent.ToolEnvironment{SessionID: "agent_child", SessionFile: "/tmp/child.jsonl"})
	type executeResult struct {
		err error
	}
	resultCh := make(chan executeResult, 1)
	go func() {
		_, err := execute(toolCtx, "call-1", json.RawMessage(`{}`), nil)
		resultCh <- executeResult{err: err}
	}()

	if err := extEnd.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	var length [4]byte
	if _, err := io.ReadFull(extEnd, length[:]); err != nil {
		t.Fatal(err)
	}
	payload := make([]byte, binary.BigEndian.Uint32(length[:]))
	if _, err := io.ReadFull(extEnd, payload); err != nil {
		t.Fatal(err)
	}
	var request Envelope
	if err := json.Unmarshal(payload, &request); err != nil {
		t.Fatal(err)
	}
	if request.Type != MsgRequest || request.Request == nil || request.Request.Method != MethodToolCall {
		t.Fatalf("frame = %#v, want tool_call request", request)
	}
	if got := request.Request.SessionID; got != "agent_child" {
		t.Fatalf("wire session id = %q, want agent_child", got)
	}
	if got := request.Request.SessionFile; got != "/tmp/child.jsonl" {
		t.Fatalf("wire session file = %q, want /tmp/child.jsonl", got)
	}
	identity, ok := conn.toolSession(request.ID)
	if !ok {
		t.Fatalf("pending tool request %q has no session identity", request.ID)
	}
	if identity.ID != "agent_child" || identity.File != "/tmp/child.jsonl" {
		t.Fatalf("pending identity = %#v", identity)
	}

	response, err := json.Marshal(&Envelope{Type: MsgResponse, ID: request.ID, Response: &ResponsePayload{Result: json.RawMessage(`{"content":[]}`)}})
	if err != nil {
		t.Fatal(err)
	}
	var frameLength [4]byte
	binary.BigEndian.PutUint32(frameLength[:], uint32(len(response)))
	if _, err := extEnd.Write(frameLength[:]); err != nil {
		t.Fatal(err)
	}
	if _, err := extEnd.Write(response); err != nil {
		t.Fatal(err)
	}
	select {
	case result := <-resultCh:
		if result.err != nil {
			t.Fatal(result.err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("tool execute did not finish")
	}
}
