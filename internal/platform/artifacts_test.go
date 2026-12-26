package platform

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"siagent/internal/channels"
	agentruntime "siagent/internal/runtime"
)

// outboundFixturePlugin declares outbound file support and records every
// delivery it receives. It stands in for the WeCom bot without a vendor socket.
type outboundFixturePlugin struct {
	sent      []channels.Delivery
	staged    [][]byte
	outboxDir string
}

func (*outboundFixturePlugin) Descriptor() channels.Descriptor {
	return channels.Descriptor{ID: "fixture-outbound", Name: "Fixture outbound", Transport: "websocket", Streaming: true, OutboundFiles: true, MaxTextBytes: 1024, IdentityFields: []string{"account"}, Fields: []channels.Field{
		{Key: "account", Label: "Account", Required: true},
		{Key: "token", Label: "Token", Secret: true, Required: true},
	}}
}
func (*outboundFixturePlugin) Validate(channels.Config) error { return nil }
func (p *outboundFixturePlugin) Open(_ context.Context, c channels.Config, _ channels.Receive) (channels.Connection, error) {
	p.outboxDir = c.OutboxDir
	return p, nil
}
func (p *outboundFixturePlugin) Send(_ context.Context, d channels.Delivery) channels.Result {
	p.sent = append(p.sent, d)
	for _, file := range d.Files {
		data, err := os.ReadFile(filepath.Join(p.outboxDir, file.File))
		if err != nil {
			return channels.Result{State: "failed", Code: 40001, Message: "staged artifact missing"}
		}
		p.staged = append(p.staged, data)
	}
	return channels.Result{State: "sent"}
}
func (*outboundFixturePlugin) Status() channels.Status { return channels.Status{State: "connected"} }
func (*outboundFixturePlugin) Close()                  {}

func newOutboundChannel(t *testing.T, f *fixture) (Channel, *outboundFixturePlugin) {
	t.Helper()
	plugin := &outboundFixturePlugin{}
	if err := f.server.ConfigureChannelPlugins("node", "unused", []channels.Plugin{
		func(channels.PluginOptions) (channels.Provider, error) { return plugin, nil },
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.server.closeChannelConnections)
	response := f.request(t, "POST", "/api/channels", map[string]any{
		"provider": "fixture-outbound", "config": map[string]string{"account": "member"},
		"secrets": map[string]string{"token": "channel-secret"}, "agent_id": "default", "enabled": true, "confirm": true,
	}, true, nil)
	requireStatus(t, response, 201)
	var c Channel
	if err := json.Unmarshal(response.Body.Bytes(), &c); err != nil {
		t.Fatal(err)
	}
	if err := f.server.syncChannelConnections(context.Background()); err != nil {
		t.Fatal(err)
	}
	return c, plugin
}

// enableWorkspaceTools saves the Agent policy with workspace tools on.
func enableWorkspaceTools(t *testing.T, f *fixture) {
	t.Helper()
	a, err := f.server.agentByID("default")
	if err != nil {
		t.Fatal(err)
	}
	response := f.request(t, "PUT", "/api/agents/default", map[string]any{
		"name": a.Name, "instructions": a.Instructions, "enabled": a.Enabled, "model_id": a.ModelID,
		"policy": map[string]any{"advanced_tools": true},
	}, true, nil)
	requireStatus(t, response, 200)
}

func writeWorkspaceFile(t *testing.T, f *fixture, agent, name string, data []byte) {
	t.Helper()
	root := filepath.Join(f.directory, "workspaces", agent)
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, name), data, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestDeliverFileRecordsArtifactForWebAndChannel(t *testing.T) {
	f := newFixture(t)
	f.setup(t)
	f.model(t, "fixture", "secret")
	enableWorkspaceTools(t, f)
	c, plugin := newOutboundChannel(t, f)
	if err := f.server.receiveChannel(context.Background(), c.ID, c.Version, channels.Incoming{ID: "m-artifact", ChatType: "single", SenderID: "member", Kind: "text", Text: "生成报告", ReplyContext: map[string]string{"req_id": "req-artifact", "sender": "member", "received_at": "1"}}); err != nil {
		t.Fatal(err)
	}
	if err := f.server.admitChannelInbox(context.Background()); err != nil {
		t.Fatal(err)
	}
	run := f.runtime.requests[0]["run_id"].(string)
	if f.runtime.requests[0]["artifacts"] != true {
		t.Fatal("outbound channel did not enable artifact delivery for the run")
	}
	emit(t, f, run, "run_started", 1)
	writeWorkspaceFile(t, f, "default", "report.md", []byte("# 季度报告\n"))
	payload, _ := json.Marshal(map[string]any{"files": []map[string]string{{"path": "report.md"}}})
	if err := f.server.HandleEvent(agentruntime.Event{Type: "artifact_request", RequestID: "artifact-1", RunID: run, Data: payload}); err != nil {
		t.Fatal(err)
	}
	// The platform answers the private RPC and stores one attachment row.
	var reply map[string]any
	for _, request := range f.runtime.requests {
		if request["type"] == "artifact_result" {
			reply = request
		}
	}
	if reply == nil {
		t.Fatal("artifact RPC did not answer")
	}
	data := reply["data"].(map[string]any)
	if data["ok"] != true {
		t.Fatalf("artifact was rejected: %#v", data)
	}
	var attachmentID, origin string
	if err := f.store.db.QueryRow("SELECT id,origin FROM attachments WHERE run_id=?", run).Scan(&attachmentID, &origin); err != nil || origin != artifactOrigin {
		t.Fatalf("artifact row missing: %q %v", origin, err)
	}
	// The artifact is linked to the assistant message so the Web view shows it.
	raw, _ := json.Marshal(map[string]string{"answer": "报告已生成"})
	if err := f.server.HandleEvent(agentruntime.Event{Type: "run_completed", RunID: run, Sequence: 2, Data: raw}); err != nil {
		t.Fatal(err)
	}
	emit(t, f, run, "run_released", 3)
	var messageAttachments string
	if err := f.store.db.QueryRow("SELECT attachments FROM messages WHERE run_id=? AND role='assistant'", run).Scan(&messageAttachments); err != nil || !strings.Contains(messageAttachments, attachmentID) {
		t.Fatalf("assistant message did not reference the artifact: %q %v", messageAttachments, err)
	}
	// The channel reply queues the final text and then one file delivery.
	if err := f.server.prepareChannelReplies(context.Background(), time.Now()); err != nil {
		t.Fatal(err)
	}
	var fileRows int
	if err := f.store.db.QueryRow("SELECT count(*) FROM channel_outbox WHERE inbox_id IN (SELECT id FROM channel_inbox WHERE msg_id='m-artifact') AND kind='file'").Scan(&fileRows); err != nil || fileRows != 1 {
		t.Fatalf("file delivery not queued: %d %v", fileRows, err)
	}
	// One delivery per tick: the final text first, then the file.
	tickChannel(t, f, time.Now())
	tickChannel(t, f, time.Now())
	var finalState, fileState string
	if err := f.store.db.QueryRow("SELECT state FROM channel_outbox WHERE inbox_id IN (SELECT id FROM channel_inbox WHERE msg_id='m-artifact') AND kind='final'").Scan(&finalState); err != nil || finalState != "sent" {
		t.Fatalf("final text not delivered first: %q %v", finalState, err)
	}
	if err := f.store.db.QueryRow("SELECT state FROM channel_outbox WHERE inbox_id IN (SELECT id FROM channel_inbox WHERE msg_id='m-artifact') AND kind='file'").Scan(&fileState); err != nil || fileState != "sent" {
		t.Fatalf("file delivery not sent: %q %v", fileState, err)
	}
	// The adapter received the staged bytes and the staging copy was removed.
	if len(plugin.sent) != 2 || plugin.sent[1].Kind != channelKindFile || len(plugin.sent[1].Files) != 1 {
		t.Fatalf("unexpected deliveries: %+v", plugin.sent)
	}
	if string(plugin.staged[0]) != "# 季度报告\n" || plugin.sent[1].Files[0].Name != "report.md" {
		t.Fatalf("wrong staged artifact: %q %+v", plugin.staged[0], plugin.sent[1].Files)
	}
	entries, _ := os.ReadDir(filepath.Join(f.directory, "channel-media", c.ID, "outbox"))
	if len(entries) != 0 {
		t.Fatalf("outbox staging was not cleaned: %d", len(entries))
	}
}

func TestDeliverFileRejectsUnsafePathsAndSizes(t *testing.T) {
	f := newFixture(t)
	f.setup(t)
	f.model(t, "fixture", "secret")
	enableWorkspaceTools(t, f)
	chat := f.conversation(t)
	run := f.start(t, chat, "make a file")
	emit(t, f, run, "run_started", 1)
	writeWorkspaceFile(t, f, "default", "ok.txt", []byte("hello"))
	// A file outside the workspace, reached through a symlink, must be rejected.
	outside := filepath.Join(f.directory, "platform.sqlite")
	if err := os.Symlink(outside, filepath.Join(f.directory, "workspaces", "default", "escape.txt")); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		file map[string]string
		want string
	}{
		{"traversal", map[string]string{"path": "../other/secret.txt"}, "工作区"},
		{"absolute", map[string]string{"path": "/etc/passwd"}, "相对路径"},
		{"symlink", map[string]string{"path": "escape.txt"}, "工作区"},
		{"missing", map[string]string{"path": "absent.txt"}, "不存在"},
	}
	for _, tc := range cases {
		payload, _ := json.Marshal(map[string]any{"files": []map[string]string{tc.file}})
		_ = f.server.HandleEvent(agentruntime.Event{Type: "artifact_request", RequestID: "artifact-" + tc.name, RunID: run, Data: payload})
		var reply map[string]any
		for _, request := range f.runtime.requests {
			if request["type"] == "artifact_result" && request["request_id"] == "artifact-"+tc.name {
				reply = request
			}
		}
		data := reply["data"].(map[string]any)
		if data["ok"] == true || !strings.Contains(data["error"].(string), tc.want) {
			t.Fatalf("%s was not rejected: %#v", tc.name, data)
		}
	}
	// An oversized artifact is refused before it consumes storage.
	big := make([]byte, 10<<20+1)
	if err := os.WriteFile(filepath.Join(f.directory, "workspaces", "default", "big.bin"), big, 0600); err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(map[string]any{"files": []map[string]string{{"path": "big.bin"}}})
	_ = f.server.HandleEvent(agentruntime.Event{Type: "artifact_request", RequestID: "artifact-big", RunID: run, Data: payload})
	for _, request := range f.runtime.requests {
		if request["type"] == "artifact_result" && request["request_id"] == "artifact-big" {
			if request["data"].(map[string]any)["ok"] == true {
				t.Fatal("oversized artifact was accepted")
			}
		}
	}
	var count int
	if err := f.store.db.QueryRow("SELECT count(*) FROM attachments WHERE run_id=?", run).Scan(&count); err != nil || count != 0 {
		t.Fatalf("rejected artifacts were stored: %d %v", count, err)
	}
}

func TestDeliverFileNeedsWorkspaceToolsAndCapableChannel(t *testing.T) {
	f := newFixture(t)
	f.setup(t)
	f.model(t, "fixture", "secret")
	// Without workspace tools enabled the model cannot deliver files.
	chat := f.conversation(t)
	run := f.start(t, chat, "make a file")
	emit(t, f, run, "run_started", 1)
	if f.runtime.requests[0]["artifacts"] != nil {
		t.Fatal("artifact delivery advertised without workspace tools")
	}
	writeWorkspaceFile(t, f, "default", "ok.txt", []byte("hello"))
	payload, _ := json.Marshal(map[string]any{"files": []map[string]string{{"path": "ok.txt"}}})
	_ = f.server.HandleEvent(agentruntime.Event{Type: "artifact_request", RequestID: "artifact-off", RunID: run, Data: payload})
	for _, request := range f.runtime.requests {
		if request["type"] == "artifact_result" && request["request_id"] == "artifact-off" {
			if request["data"].(map[string]any)["ok"] == true {
				t.Fatal("artifact accepted while workspace tools are off")
			}
		}
	}
	// A channel adapter without outbound file support does not advertise it.
	enableWorkspaceTools(t, f)
	plugin := &streamingFixturePlugin{}
	if err := f.server.ConfigureChannelPlugins("node", "unused", []channels.Plugin{
		func(channels.PluginOptions) (channels.Provider, error) { return plugin, nil },
	}); err != nil {
		t.Fatal(err)
	}
	c, _ := newStreamingChannel(t, f)
	if err := f.server.receiveChannel(context.Background(), c.ID, c.Version, channels.Incoming{ID: "text-only", ChatType: "single", SenderID: "member", Kind: "text", Text: "hi", ReplyContext: map[string]string{"req_id": "r1", "sender": "member"}}); err != nil {
		t.Fatal(err)
	}
	if err := f.server.admitChannelInbox(context.Background()); err != nil {
		t.Fatal(err)
	}
	if f.runtime.requests[len(f.runtime.requests)-1]["artifacts"] != nil {
		t.Fatal("artifact delivery advertised to a channel that cannot send files")
	}
}
