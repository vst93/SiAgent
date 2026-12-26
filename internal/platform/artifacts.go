package platform

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"siagent/internal/channels"
	agentruntime "siagent/internal/runtime"
)

// Agent artifacts are files a run produced inside its own workspace and asked
// the platform to deliver. They reuse the ordinary attachment row (origin =
// "artifact") so the Web history shows and downloads them with the same
// authenticated endpoint as user uploads. A channel reply additionally stages
// the same file for the adapter and records a kind="file" outbox row.

const (
	artifactOrigin   = "artifact"
	maxArtifactFiles = 8
	maxArtifactName  = 200
)

// deliverFile is one file the model explicitly asked to hand to the user. The
// path is workspace-relative; the platform resolves and validates it again, so
// the model can never reach outside its own workspace.
type deliverFile struct {
	Path string `json:"path"`
	Name string `json:"name,omitempty"`
}

// artifactRequest is the private Runtime RPC used by the deliver_file tool.
// Like the knowledge RPC it is scoped to one run and never enters the public
// run event log with file contents.
type artifactRequest struct {
	RunID  string
	Files  []deliverFile
	Result chan artifactResult
}

type artifactResult struct {
	OK      bool              `json:"ok"`
	Error   string            `json:"error,omitempty"`
	Files   []artifactSummary `json:"files,omitempty"`
	Message string            `json:"message,omitempty"`
}

type artifactSummary struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Mime string `json:"mime,omitempty"`
	Kind string `json:"kind,omitempty"`
	Size int64  `json:"size"`
}

// agentWorkspace is the only root an Agent artifact may come from.
func (s *Server) agentWorkspace(agentID string) string {
	return filepath.Join(s.store.directory, "workspaces", agentID)
}

// resolveArtifactPath resolves a workspace-relative path and rejects anything
// that escapes the workspace through "..", an absolute path or a symlink.
func resolveArtifactPath(workspace, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 1024 || strings.ContainsAny(raw, "\x00\r\n") || utf8.ValidString(raw) == false {
		return "", errors.New("文件路径无效。")
	}
	if filepath.IsAbs(raw) {
		return "", errors.New("请提供工作区内的相对路径。")
	}
	root, err := filepath.Abs(workspace)
	if err != nil {
		return "", err
	}
	joined := filepath.Join(root, filepath.Clean(raw))
	relative, err := filepath.Rel(root, joined)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", errors.New("文件必须位于当前助手的工作区内。")
	}
	// Resolve symlinks before trusting the path: a link inside the workspace
	// must not expose files elsewhere on the host.
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", errors.New("当前助手还没有工作区。")
	}
	realTarget, err := filepath.EvalSymlinks(joined)
	if err != nil {
		return "", errors.New("文件不存在或无法读取。")
	}
	if realTarget != realRoot && !strings.HasPrefix(realTarget, realRoot+string(filepath.Separator)) {
		return "", errors.New("文件必须位于当前助手的工作区内。")
	}
	return realTarget, nil
}

// safeArtifactName keeps a readable display name without trusting the model or
// the source path for separators or unbounded length.
func safeArtifactName(raw, fallback string) string {
	name := strings.TrimSpace(filepath.Base(strings.ReplaceAll(raw, "\\", "/")))
	if name == "" || name == "." || name == ".." || !utf8.ValidString(name) || len(name) > maxArtifactName {
		name = filepath.Base(fallback)
		if name == "" || name == "." || name == ".." || len(name) > maxArtifactName {
			name = "产物"
		}
	}
	return name
}

// artifactContentType decides the display and delivery kind from the extension
// the same way a Web upload does. Unknown types are still delivered as plain
// files; only the image classification affects the channel message type.
func artifactContentType(name string) (mime, kind string) {
	ext := strings.ToLower(filepath.Ext(name))
	if value, ok := imageTypes[ext]; ok {
		return value, "image"
	}
	if value, ok := fileTypes[ext]; ok {
		return value, "file"
	}
	return "application/octet-stream", "file"
}

// channelOutboundFileLimit is the vendor's ordinary-file ceiling (20 MiB). It is
// lower than the Web attachment limit and applies only to channel delivery; the
// artifact is still kept for Web download when it exceeds this.
const channelOutboundFileLimit = 20 << 20

// recordArtifacts validates, copies and registers files the model asked to
// deliver for one run. It runs under s.mu so it can join the same transaction
// that reads the run snapshot. Returns an error only for protocol faults; a
// rejected file is reported in the result so the model can explain it.
func (s *Server) recordArtifacts(runID string, files []deliverFile) artifactResult {
	if len(files) == 0 {
		return artifactResult{OK: false, Error: "请指定要发送的工作区文件。"}
	}
	if len(files) > maxArtifactFiles {
		return artifactResult{OK: false, Error: fmt.Sprintf("一次最多发送 %d 个文件。", maxArtifactFiles)}
	}
	var status, config, conversationID string
	if err := s.store.db.QueryRow("SELECT status,config,conversation_id FROM runs WHERE id=?", runID).Scan(&status, &config, &conversationID); err != nil {
		return artifactResult{OK: false, Error: "当前任务不存在。"}
	}
	if status != "running" && status != "cancelling" {
		return artifactResult{OK: false, Error: "任务已结束，不能再发送文件。"}
	}
	var snapshot runConfig
	if err := json.Unmarshal([]byte(config), &snapshot); err != nil {
		return artifactResult{OK: false, Error: "任务配置无效。"}
	}
	if !snapshot.Agent.Policy.AdvancedTools || s.advancedToolsDisabled {
		return artifactResult{OK: false, Error: "此助手未开启本地工作区工具，不能发送文件。"}
	}
	workspace := s.agentWorkspace(snapshot.Agent.ID)
	// The artifact belongs to the assistant message of this run.
	var messageID int64
	if err := s.store.db.QueryRow("SELECT id FROM messages WHERE run_id=? AND role='assistant'", runID).Scan(&messageID); err != nil {
		return artifactResult{OK: false, Error: "当前任务还没有可关联的消息。"}
	}
	if err := os.MkdirAll(attachmentDir(s.store.directory), 0700); err != nil {
		return artifactResult{OK: false, Error: "无法保存产物文件。"}
	}
	existingCount, existingBytes, err := s.conversationAttachmentUsage(conversationID)
	if err != nil {
		return artifactResult{OK: false, Error: "无法读取会话附件用量。"}
	}
	var totalBytes int64
	summary := make([]artifactSummary, 0, len(files))
	seen := map[string]bool{}
	prepared := make([]struct {
		path, name, mime, kind, relative string
		size                             int64
		data                             []byte
	}, 0, len(files))
	for _, file := range files {
		target, err := resolveArtifactPath(workspace, file.Path)
		if err != nil {
			return artifactResult{OK: false, Error: err.Error()}
		}
		if seen[target] {
			continue
		}
		seen[target] = true
		info, err := os.Lstat(target)
		if err != nil || !info.Mode().IsRegular() {
			return artifactResult{OK: false, Error: "只能发送工作区内的普通文件。"}
		}
		if info.Size() == 0 {
			return artifactResult{OK: false, Error: "文件为空，未发送：" + safeArtifactName(file.Name, target)}
		}
		if info.Size() > s.attachmentLimits.MaxFileBytes {
			return artifactResult{OK: false, Error: fmt.Sprintf("文件超过 %d MiB 上限，未发送：%s", s.attachmentLimits.MaxFileBytes>>20, safeArtifactName(file.Name, target))}
		}
		if existingCount+len(prepared)+1 > s.attachmentLimits.MaxConversationCount || existingBytes+totalBytes+info.Size() > s.attachmentLimits.MaxConversationBytes {
			return artifactResult{OK: false, Error: "该会话附件已达上限，未发送新文件。"}
		}
		name := safeArtifactName(file.Name, target)
		if name == "" {
			name = safeArtifactName("", target)
		}
		data, err := os.ReadFile(target)
		if err != nil {
			return artifactResult{OK: false, Error: "无法读取文件：" + name}
		}
		if int64(len(data)) > s.attachmentLimits.MaxFileBytes {
			return artifactResult{OK: false, Error: "文件读取后超过大小上限：" + name}
		}
		// Delivering the same file again in one run reuses the artifact instead
		// of duplicating it in the reply.
		var existing artifactSummary
		existingErr := s.store.db.QueryRow("SELECT id,name,mime,kind,size FROM attachments WHERE run_id=? AND origin=? AND name=? AND size=?", runID, artifactOrigin, name, int64(len(data))).Scan(&existing.ID, &existing.Name, &existing.Mime, &existing.Kind, &existing.Size)
		if existingErr == nil {
			summary = append(summary, existing)
			continue
		}
		if existingErr != sql.ErrNoRows {
			return artifactResult{OK: false, Error: "无法读取已有产物。"}
		}
		mime, kind := artifactContentType(name)
		if kind == "image" && int64(len(data)) > s.attachmentLimits.MaxImageBytes {
			// A large picture is still a file; do not reject what a member could
			// receive as an ordinary document.
			mime, kind = "application/octet-stream", "file"
		}
		if kind == "image" {
			detected := http.DetectContentType(data)
			if !strings.HasPrefix(detected, "image/") {
				mime, kind = "application/octet-stream", "file"
			} else {
				mime = detected
			}
		}
		totalBytes += int64(len(data))
		prepared = append(prepared, struct {
			path, name, mime, kind, relative string
			size                             int64
			data                             []byte
		}{path: target, name: name, mime: mime, kind: kind, size: int64(len(data)), data: data})
	}
	if len(prepared) == 0 {
		return artifactResult{OK: false, Error: "没有可发送的新文件。"}
	}
	tx, err := s.store.db.Begin()
	if err != nil {
		return artifactResult{OK: false, Error: "无法保存产物文件。"}
	}
	defer tx.Rollback()
	written := make([]string, 0, len(prepared))
	rollback := func() {
		for _, path := range written {
			_ = os.Remove(path)
		}
	}
	for _, item := range prepared {
		attachmentID := id()
		relative := filepath.Join("attachments", attachmentID+filepath.Ext(item.name))
		target := filepath.Join(s.store.directory, relative)
		if err := os.WriteFile(target, item.data, 0600); err != nil {
			rollback()
			return artifactResult{OK: false, Error: "无法保存产物文件。"}
		}
		written = append(written, target)
		if _, err := tx.Exec("INSERT INTO attachments(id,conversation_id,run_id,name,mime,kind,size,path,extracted,linked,created,origin) VALUES(?,?,?,?,?,?,?,?,'',1,?,?)", attachmentID, conversationID, runID, item.name, item.mime, item.kind, item.size, relative, time.Now().UnixMilli(), artifactOrigin); err != nil {
			rollback()
			return artifactResult{OK: false, Error: "无法保存产物文件。"}
		}
		summary = append(summary, artifactSummary{ID: attachmentID, Name: item.name, Mime: item.mime, Kind: item.kind, Size: item.size})
	}
	// Attach the artifacts to the assistant message so the Web view renders them.
	var current string
	if err := tx.QueryRow("SELECT attachments FROM messages WHERE id=?", messageID).Scan(&current); err != nil {
		rollback()
		return artifactResult{OK: false, Error: "无法关联产物消息。"}
	}
	list := []Attachment{}
	if current != "" && current != "[]" {
		_ = json.Unmarshal([]byte(current), &list)
	}
	for _, item := range summary {
		if containsAttachment(list, item.ID) {
			continue
		}
		list = append(list, Attachment{ID: item.ID, Name: item.Name, MIME: item.Mime, Kind: item.Kind, Size: item.Size, Created: time.Now().UnixMilli(), ConversationID: conversationID})
	}
	encoded, _ := json.Marshal(list)
	if _, err := tx.Exec("UPDATE messages SET attachments=? WHERE id=?", string(encoded), messageID); err != nil {
		rollback()
		return artifactResult{OK: false, Error: "无法关联产物消息。"}
	}
	if err := tx.Commit(); err != nil {
		rollback()
		return artifactResult{OK: false, Error: "无法保存产物文件。"}
	}
	return artifactResult{OK: true, Files: summary, Message: "文件已加入本轮回复，完成后会发送给用户。"}
}

func containsAttachment(list []Attachment, id string) bool {
	for _, item := range list {
		if item.ID == id {
			return true
		}
	}
	return false
}

func (s *Server) conversationAttachmentUsage(conversationID string) (int, int64, error) {
	var count int
	var used int64
	if err := s.store.db.QueryRow("SELECT count(*),coalesce(sum(size),0) FROM attachments WHERE conversation_id=?", conversationID).Scan(&count, &used); err != nil {
		return 0, 0, err
	}
	return count, used, nil
}

// queueChannelArtifacts creates one outbox row per artifact after the final
// text row, so ordering is text first, then files. Files are stored as the
// outbox `files` JSON list; one row carries one file to keep retry and blocked
// semantics per file.
func (s *Server) queueChannelArtifacts(tx *sql.Tx, inbox, channel, member, runID string, now int64) error {
	if runID == "" {
		return nil
	}
	var provider string
	if err := tx.QueryRow("SELECT provider FROM channels WHERE id=?", channel).Scan(&provider); err != nil {
		return err
	}
	entry, ok := s.channelProviders.Get(provider)
	if !ok || !entry.Descriptor().OutboundFiles {
		return nil
	}
	// The caller holds one transaction and the store has a single connection, so
	// read the artifacts through tx instead of a second pooled query.
	rows, err := tx.Query("SELECT id,name,mime,size FROM attachments WHERE run_id=? AND origin=? ORDER BY created,rowid", runID, artifactOrigin)
	if err != nil {
		return err
	}
	artifacts := []storedAttachment{}
	for rows.Next() {
		var item storedAttachment
		if err := rows.Scan(&item.ID, &item.Name, &item.MIME, &item.Size); err != nil {
			rows.Close()
			return err
		}
		artifacts = append(artifacts, item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	if len(artifacts) == 0 {
		return nil
	}
	// The channel carries at most the vendor's 20 MiB ordinary-file ceiling and
	// the platform's per-message byte budget.
	selected := []storedAttachment{}
	var total int64
	for _, item := range artifacts {
		if item.Size > channelOutboundFileLimit || total+item.Size > s.attachmentLimits.MaxMessageBytes {
			continue
		}
		selected = append(selected, item)
		total += item.Size
	}
	for index, item := range selected {
		file := channels.DeliveryFile{Name: item.Name, Mime: item.MIME, File: item.ID}
		encoded, _ := json.Marshal([]channels.DeliveryFile{file})
		if _, err := tx.Exec("INSERT OR IGNORE INTO channel_outbox(id,inbox_id,channel_id,member,kind,part,total,content,files,created) VALUES(?,?,?,?,?,?,?,?,?,?)", id(), inbox, channel, member, channelKindFile, index, len(selected), "", string(encoded), now); err != nil {
			return err
		}
	}
	return nil
}

// stageOutboxFiles copies the artifact referenced by an outbox row into the
// channel's outbox staging directory and returns the delivery list. The adapter
// reads those files and the platform removes them after Send.
func (s *Server) stageOutboxFiles(channelID, deliveryID string, raw string) ([]channels.DeliveryFile, []string, error) {
	if raw == "" || raw == "[]" {
		return nil, nil, nil
	}
	var requested []channels.DeliveryFile
	if err := json.Unmarshal([]byte(raw), &requested); err != nil {
		return nil, nil, err
	}
	directory := filepath.Join(s.channelMediaDir(channelID), "outbox")
	if err := os.MkdirAll(directory, 0700); err != nil {
		return nil, nil, err
	}
	staged := make([]channels.DeliveryFile, 0, len(requested))
	written := []string{}
	cleanup := func() {
		for _, path := range written {
			_ = os.Remove(path)
		}
	}
	for _, file := range requested {
		var path, name, mime string
		var size int64
		err := s.store.db.QueryRow("SELECT path,name,mime,size FROM attachments WHERE id=? AND conversation_id=(SELECT conversation_id FROM channel_inbox WHERE id=(SELECT inbox_id FROM channel_outbox WHERE id=?))", file.File, deliveryID).Scan(&path, &name, &mime, &size)
		if err != nil {
			cleanup()
			return nil, nil, errors.New("产物文件不存在。")
		}
		if size <= 0 || size > channelOutboundFileLimit {
			cleanup()
			return nil, nil, errors.New("产物文件超过渠道大小上限。")
		}
		data, err := os.ReadFile(filepath.Join(s.store.directory, filepath.Clean(path)))
		if err != nil {
			cleanup()
			return nil, nil, errors.New("产物文件无法读取。")
		}
		base := fmt.Sprintf("%s-%s", deliveryID, filepath.Base(filepath.Clean(path)))
		base = strings.Map(func(r rune) rune {
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
				return r
			}
			return '_'
		}, base)
		target := filepath.Join(directory, base)
		if err := os.WriteFile(target, data, 0600); err != nil {
			cleanup()
			return nil, nil, err
		}
		written = append(written, target)
		if file.Name == "" {
			file.Name = name
		}
		if file.Mime == "" {
			file.Mime = mime
		}
		staged = append(staged, channels.DeliveryFile{Name: file.Name, Mime: file.Mime, File: base})
	}
	return staged, written, nil
}

// artifactRequest handles the private Runtime RPC from the deliver_file tool.
// It runs under s.mu so the artifact rows join the same conversation snapshot
// the reply builder reads. A cancellation simply stops waiting; files already
// recorded remain valid artifacts for the run.
func (s *Server) artifactRequest(event agentruntime.Event) error {
	if event.Type == "artifact_cancel" {
		return nil
	}
	reply := func(result artifactResult) {
		// The Runtime RPC envelope mirrors the knowledge RPC: ok/result/error.
		_ = s.runtime.Send(map[string]any{"v": 1, "type": "artifact_result", "request_id": event.RequestID, "data": map[string]any{"ok": result.OK, "result": result, "error": result.Error}})
	}
	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		reply(artifactResult{OK: false, Error: "服务正在停止，暂不能交付文件。"})
		return nil
	}
	var request struct {
		Files []deliverFile `json:"files"`
	}
	if err := json.Unmarshal(event.Data, &request); err != nil {
		s.mu.Unlock()
		reply(artifactResult{OK: false, Error: "文件交付请求格式无效。"})
		return nil
	}
	result := s.recordArtifacts(event.RunID, request.Files)
	s.mu.Unlock()
	reply(result)
	return nil
}
