// Package channels defines the transport boundary. Providers never access platform
// databases, model credentials or the Agent runtime.
package channels

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

type Field struct {
	Key      string `json:"key"`
	Label    string `json:"label"`
	Secret   bool   `json:"secret,omitempty"`
	Required bool   `json:"required,omitempty"`
	Type     string `json:"type,omitempty"`
	Help     string `json:"help,omitempty"`
}
type Descriptor struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Description    string   `json:"description"`
	Documentation  string   `json:"documentation,omitempty"`
	Transport      string   `json:"transport"`
	Fields         []Field  `json:"fields"`
	IdentityFields []string `json:"identity_fields"`
	MaxTextBytes   int      `json:"max_text_bytes"`
	Legacy         bool     `json:"legacy,omitempty"`
	// Streaming reports that the same outbound message can be updated in place
	// under a stable stream identifier. It lets the platform acknowledge a
	// message, publish drafts, and finish the answer without extra messages.
	Streaming bool `json:"streaming,omitempty"`
	// Images reports that the adapter can download and supply inbound images.
	// Without it the platform rejects image messages with a text-only notice
	// instead of promising a capability the transport does not have.
	Images bool `json:"images,omitempty"`
	// Files reports support for downloaded document attachments.
	Files bool `json:"files,omitempty"`
	// OutboundFiles reports that the adapter can upload and send files to the
	// member. Without it the platform keeps artifacts Web-only and tells the
	// member where to find them instead of promising a delivery it cannot make.
	OutboundFiles bool `json:"outbound_files,omitempty"`
	// Priority orders adapters in the console so the recommended entry stays
	// first; legacy adapters always sort last regardless.
	Priority int `json:"priority,omitempty"`
	// Login reports that the adapter can complete an interactive vendor login
	// (for example a QR scan) instead of requiring pasted credentials.
	Login bool `json:"login,omitempty"`
}
type Config struct {
	ID       string            `json:"id"`
	Provider string            `json:"provider"`
	Version  int               `json:"version"`
	Values   map[string]string `json:"config"`
	Secrets  map[string]string `json:"secrets"`
	// MediaDir is a private staging directory the platform owns for this channel.
	// A process adapter writes downloaded inbound media there and declares only
	// the base file name, so images never travel inside a protocol frame.
	MediaDir string `json:"media_dir,omitempty"`
	// OutboxDir is the platform-owned staging directory for outbound files. The
	// platform copies one artifact there per send and names it in Delivery.Files;
	// the adapter reads it, uploads it and reports the vendor result. Bytes never
	// travel inside a protocol frame.
	OutboxDir string `json:"outbox_dir,omitempty"`
}

// IncomingImage is one image the adapter downloaded and decrypted for a single
// inbound message. It carries either inline base64 data or the base name of a
// file staged in Config.MediaDir. The platform verifies the bytes, stores them
// as ordinary chat attachments and deletes a staged file.
type IncomingImage struct {
	Name string `json:"name,omitempty"`
	Mime string `json:"mime,omitempty"`
	Data string `json:"data,omitempty"`
	File string `json:"file,omitempty"`
}
type Incoming struct {
	ChatType     string            `json:"chat_type,omitempty"`
	SenderID     string            `json:"sender_id,omitempty"`
	GroupID      string            `json:"group_id,omitempty"`
	Fingerprint  string            `json:"-"`
	ID           string            `json:"id"`
	Session      string            `json:"session"`
	Kind         string            `json:"kind"`
	Text         string            `json:"text"`
	Images       []IncomingImage   `json:"images,omitempty"`
	Files        []IncomingImage   `json:"files,omitempty"`
	ReplyContext map[string]string `json:"reply_context"`
}
// DeliveryFile is one outbound artifact staged in Config.OutboxDir. File is a
// base name inside that directory; Name is the member-visible file name.
type DeliveryFile struct {
	Name string `json:"name"`
	Mime string `json:"mime,omitempty"`
	File string `json:"file"`
}
type Delivery struct {
	ID           string            `json:"id"`
	InboxID      string            `json:"inbox_id"`
	Target       string            `json:"target"`
	Text         string            `json:"text"`
	Kind         string            `json:"kind"`
	Part         int               `json:"part"`
	ReplyContext map[string]string `json:"reply_context"`
	// Files carries outbound artifacts for a kind "file" delivery. The platform
	// stages them before Send and removes them afterwards; adapters must not
	// keep the bytes or retry a send the platform already confirmed as unknown.
	Files []DeliveryFile `json:"files,omitempty"`
}
type Result struct {
	State   string `json:"state"`
	Code    int    `json:"code"`
	Message string `json:"message"`
}
type Status struct {
	State   string `json:"state"`
	Message string `json:"message"`
}
type Receive func(context.Context, Incoming) error

// Open must return promptly. Connection establishment runs independently of the
// Agent scheduler. Send reports only accepted, definite failure, or uncertainty.
type Provider interface {
	Descriptor() Descriptor
	Validate(Config) error
	Open(context.Context, Config, Receive) (Connection, error)
}

// LoginStatus is one snapshot of an interactive login. Secrets are only read by
// the platform when the channel is saved and are never returned to the browser.
type LoginStatus struct {
	// State is pending, scanned, confirmed, expired or failed.
	State   string
	Message string
	Values  map[string]string
	Secrets map[string]string
}

// LoginSession is one in-progress interactive login. The platform renders its
// code in the console, polls Status and owns the lifecycle: Close is called when
// the operator cancels, the session expires or the channel is saved.
type LoginSession interface {
	// QRCode returns the content to encode and an optional PNG image of it.
	QRCode() (string, []byte)
	Status() LoginStatus
	Close()
}

// LoginProvider is the optional capability behind Descriptor.Login.
type LoginProvider interface {
	Login(context.Context) (LoginSession, error)
}

// Plugin creates a bundled provider without access to platform storage or runtime.
type Plugin func(PluginOptions) (Provider, error)
type PluginOptions struct {
	Node         string
	WorkerScript string
}

// Worker resolves a bundled adapter entry shipped beside the configured channel
// worker. The `-channel-worker` flag keeps its compatibility meaning (the WeCom
// entrypoint) while every other bundled Node plugin loads from the same
// runtime/dist tree, so a release does not need one flag per plugin.
func (o PluginOptions) Worker(name string) string {
	if strings.TrimSpace(o.WorkerScript) == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(o.WorkerScript), "plugins", name, "worker.js")
}

type CallbackProvider interface{ CallbackPath(string) string }

// WebhookProvider authenticates vendor callbacks before invoking receive or
// verified. The host persists messages and verification with the config version.
type WebhookProvider interface {
	CallbackProvider
	ServeCallback(http.ResponseWriter, *http.Request, Config, Receive, func(context.Context) error)
}
type CredentialTester interface {
	Test(context.Context, Config) Result
}
type Connection interface {
	Send(context.Context, Delivery) Result
	Status() Status
	Close()
}
type Registry struct{ providers map[string]Provider }

func NewRegistry() *Registry { return &Registry{providers: map[string]Provider{}} }
func (r *Registry) Register(p Provider) error {
	d := p.Descriptor()
	if !regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`).MatchString(d.ID) || len(d.Fields) > 32 || len(d.IdentityFields) < 1 || d.Name == "" || len(d.Name) > 256 || d.MaxTextBytes < 256 || d.MaxTextBytes > 20000 {
		return errors.New("invalid channel provider")
	}
	if _, ok := r.providers[d.ID]; ok {
		return fmt.Errorf("duplicate channel provider %s", d.ID)
	}
	seen := map[string]bool{}
	for _, f := range d.Fields {
		if !regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`).MatchString(f.Key) || seen[f.Key] {
			return errors.New("invalid provider fields")
		}
		seen[f.Key] = true
	}
	for _, key := range d.IdentityFields {
		found := false
		for _, field := range d.Fields {
			if field.Key == key && !field.Secret && field.Required {
				found = true
			}
		}
		if !found {
			return errors.New("provider identity must use required ordinary fields")
		}
	}
	r.providers[d.ID] = p
	return nil
}
func (r *Registry) Get(id string) (Provider, bool) { p, ok := r.providers[id]; return p, ok }
func (r *Registry) Descriptors() []Descriptor {
	out := []Descriptor{}
	for _, p := range r.providers {
		out = append(out, p.Descriptor())
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Legacy != out[j].Legacy {
			return !out[i].Legacy
		}
		if out[i].Priority != out[j].Priority {
			return out[i].Priority > out[j].Priority
		}
		return out[i].ID < out[j].ID
	})
	return out
}
func ValidateFields(d Descriptor, c Config) (string, error) {
	if c.Values == nil {
		c.Values = map[string]string{}
	}
	if c.Secrets == nil {
		c.Secrets = map[string]string{}
	}
	allowed := map[string]Field{}
	for _, f := range d.Fields {
		allowed[f.Key] = f
		value := c.Values[f.Key]
		if f.Secret {
			value = c.Secrets[f.Key]
		}
		if (f.Required && strings.TrimSpace(value) == "") || len(value) > 8192 || !utf8.ValidString(value) || strings.IndexFunc(value, unicode.IsControl) >= 0 {
			return "", fmt.Errorf("请填写有效的%s。", f.Label)
		}
	}
	for key := range c.Values {
		f, ok := allowed[key]
		if !ok || f.Secret {
			return "", errors.New("渠道包含不支持的普通配置字段。")
		}
	}
	for key := range c.Secrets {
		f, ok := allowed[key]
		if !ok || !f.Secret {
			return "", errors.New("渠道包含不支持的密钥字段。")
		}
	}
	for _, field := range d.Fields {
		if field.Type == "number" && !field.Secret && c.Values[field.Key] != "" {
			n, err := strconv.ParseInt(c.Values[field.Key], 10, 64)
			if err != nil {
				return "", fmt.Errorf("%s须为整数。", field.Label)
			}
			c.Values[field.Key] = strconv.FormatInt(n, 10)
		}
	}
	identity := []string{}
	for _, key := range d.IdentityFields {
		f, ok := allowed[key]
		if !ok || f.Secret || c.Values[key] == "" {
			return "", errors.New("渠道标识无效。")
		}
		identity = append(identity, c.Values[key])
	}
	if len(identity) == 0 {
		return "", errors.New("渠道适配器未声明连接标识。")
	}
	return strings.Join(identity, "\x1f"), nil
}

// SplitText bounds the transport payload without splitting a UTF-8 code point.
func SplitText(text string, limit int) []string {
	parts := []string{}
	for len(text) > 0 && len(parts) < 64 {
		end := min(len(text), limit)
		for end < len(text) && end > 0 && !utf8.RuneStart(text[end]) {
			end--
		}
		if end == 0 {
			break
		}
		parts = append(parts, text[:end])
		text = text[end:]
	}
	if len(parts) == 0 {
		parts = append(parts, "任务已完成，但未产生文本回复。")
	}
	if text != "" {
		parts[len(parts)-1] = "回复过长，剩余内容未发送，请在管理后台查看完整回答。"
	}
	return parts
}
