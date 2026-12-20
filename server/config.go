package main

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
)

// Config lives in ~/.harkmcp/config.json (HARKMCP_HOME overrides the folder).
type Config struct {
	Token             string        `json:"token"`      // what Hark sends: Authorization: Bearer <token>
	BridgeKey         string        `json:"bridge_key"` // what the VS Code extension sends, local only
	Host              string        `json:"host"`
	Port              int           `json:"port"`
	AllowedRoots      []string      `json:"allowed_roots"`
	ReadOnly          bool          `json:"read_only"`
	AllowShell        bool          `json:"allow_shell"`
	AllowInputControl bool          `json:"allow_input_control"`
	AllowScreenshots  bool          `json:"allow_screenshots"`
	MaxOutputChars    int           `json:"max_output_chars"`
	Tunnel            string        `json:"tunnel"`                    // quick | named | ngrok | none
	NgrokAuthtoken    string        `json:"ngrok_authtoken,omitempty"` // from dashboard.ngrok.com
	NgrokDomain       string        `json:"ngrok_domain,omitempty"`    // your free static domain, e.g. name.ngrok-free.app
	HarkAccounts      []HarkAccount `json:"hark_accounts,omitempty"`   // linked Hark accounts (multi-session)
	HarkActive        string        `json:"hark_active,omitempty"`     // id of the account that gets notified
	HarkNotify        bool          `json:"hark_notify,omitempty"`     // forward VS Code replies to Hark
	// HarkNotifyText is the message posted to Hark; [MESSAGE] is replaced by what the user wrote.
	HarkNotifyText string `json:"hark_notify_text,omitempty"`
	// HarkGuardPercent: warn and ask Hark for AGENTS.md/HANDOFF.md below this much usage left (default 10, -1 off).
	HarkGuardPercent int `json:"hark_guard_percent,omitempty"`
	// HarkNoIDEContext stops adding the VS Code context line to messages sent to Hark.
	HarkNoIDEContext bool `json:"hark_no_ide_context,omitempty"`
	// legacy single-account fields (0.4.x), migrated into HarkAccounts on load
	HarkSession           string   `json:"hark_session,omitempty"`
	HarkConversation      string   `json:"hark_conversation,omitempty"`
	HarkConversationTitle string   `json:"hark_conversation_title,omitempty"`
	TunnelName            string   `json:"tunnel_name"`               // for named
	PublicURL             string   `json:"public_url"`                // fixed URL of a named/own tunnel
	TunnelProtocol        string   `json:"tunnel_protocol,omitempty"` // force http2 | quic | auto (default: try in turn)
	TunnelEdges           []string `json:"tunnel_edges,omitempty"`    // force these edge IP[:port]s
	TunnelBind            string   `json:"tunnel_bind,omitempty"`     // local IP for cloudflared's edge connections, or "default"
}

// HarkAccount is one linked Hark sign-in (its session cookie) and the chat it notifies.
type HarkAccount struct {
	ID                string `json:"id"`
	Label             string `json:"label,omitempty"`
	Email             string `json:"email,omitempty"`
	Name              string `json:"name,omitempty"`
	Session           string `json:"session"`
	Conversation      string `json:"conversation,omitempty"` // empty = main chat
	ConversationTitle string `json:"conversation_title,omitempty"`
}

const defaultNotifyText = "A message from HarkMCP has been sent by the user: [MESSAGE]"

func homeDir() string {
	if h := os.Getenv("HARKMCP_HOME"); h != "" {
		return h
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".harkmcp")
}

func configPath() string { return filepath.Join(homeDir(), "config.json") }
func statusPath() string { return filepath.Join(homeDir(), "status.json") }
func auditPath() string  { return filepath.Join(homeDir(), "audit.log") }
func logPath() string    { return filepath.Join(homeDir(), "server.log") }
func binDir() string     { return filepath.Join(homeDir(), "bin") }

func randomString(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func newToken() string { return "hark_" + randomString(32) }

func loadConfig() (*Config, error) {
	_ = os.MkdirAll(homeDir(), 0o700)
	c := &Config{Host: "127.0.0.1", Port: 8765, AllowShell: true, AllowInputControl: true,
		AllowScreenshots: true, MaxOutputChars: 30_000, Tunnel: "quick"}
	if b, err := os.ReadFile(configPath()); err == nil {
		if err := json.Unmarshal(b, c); err != nil {
			return nil, err
		}
	}
	changed := false
	if c.Token == "" {
		c.Token, changed = newToken(), true
	}
	if c.BridgeKey == "" {
		c.BridgeKey, changed = randomString(24), true
	}
	if c.Port == 0 {
		c.Port = 8765
	}
	if c.Host == "" {
		c.Host = "127.0.0.1"
	}
	if c.MaxOutputChars == 0 || c.MaxOutputChars == 100_000 {
		c.MaxOutputChars = 30_000
	}
	if c.Tunnel == "" {
		c.Tunnel = "quick"
	}
	if c.HarkSession != "" {
		acc := HarkAccount{ID: randomString(6), Session: c.HarkSession, Conversation: c.HarkConversation,
			ConversationTitle: c.HarkConversationTitle}
		c.HarkAccounts = append(c.HarkAccounts, acc)
		if c.HarkActive == "" {
			c.HarkActive = acc.ID
		}
		c.HarkSession, c.HarkConversation, c.HarkConversationTitle = "", "", ""
		changed = true
	}
	if c.HarkNotifyText == "" || c.HarkNotifyText == "check messages" {
		c.HarkNotifyText = defaultNotifyText
	}
	if changed {
		return c, c.save()
	}
	return c, nil
}

func (c *Config) save() error {
	_ = os.MkdirAll(homeDir(), 0o700)
	b, _ := json.MarshalIndent(c, "", "  ")
	return os.WriteFile(configPath(), b, 0o600)
}
