package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

type Config struct {
	Port           int
	StorageDriver  string
	StorageRoot    string
	StorageBucket  string
	SigningSecret  []byte
	JWTSecret      []byte
	AccessTokenTTL int
	OAuthClients   map[string]string
	IconProfile    IconProfile
	PostProfile    PostProfile
}

type IconProfile struct {
	Profile        string   `yaml:"profile"`
	Mode           string   `yaml:"mode"`
	AllowedDims    []int    `yaml:"allowed_dims"`
	AllowedFormats []string `yaml:"allowed_formats"`
	AspectRatio    string   `yaml:"aspect_ratio"`
	MaxBytes       int64    `yaml:"max_bytes"`
}

type PostVariant struct {
	Name        string `yaml:"name"`
	MaxLongEdge int    `yaml:"max_long_edge"`
}

type PostProfile struct {
	Profile       string        `yaml:"profile"`
	Mode          string        `yaml:"mode"`
	OutputFormat  string        `yaml:"output_format"`
	MaxInputBytes int64         `yaml:"max_input_bytes"`
	Variants      []PostVariant `yaml:"variants"`
}

func Load() (*Config, error) {
	cfg := &Config{
		Port:           envInt("PORT", 8080),
		StorageDriver:  envStr("STORAGE_DRIVER", "localfs"),
		StorageRoot:    envStr("STORAGE_ROOT", "./.data"),
		StorageBucket:  envStr("STORAGE_BUCKET", "images"),
		SigningSecret:  []byte(envStr("SIGNING_SECRET", "")),
		JWTSecret:      []byte(envStr("JWT_SECRET", "")),
		AccessTokenTTL: envInt("ACCESS_TOKEN_TTL_SECONDS", 3600),
	}
	if len(cfg.SigningSecret) == 0 {
		return nil, errors.New("SIGNING_SECRET must be set")
	}
	if len(cfg.JWTSecret) == 0 {
		return nil, errors.New("JWT_SECRET must be set")
	}
	if cfg.AccessTokenTTL <= 0 {
		return nil, errors.New("ACCESS_TOKEN_TTL_SECONDS must be > 0")
	}

	clients, err := parseOAuthClients(envStr("OAUTH_CLIENTS", ""))
	if err != nil {
		return nil, fmt.Errorf("parse OAUTH_CLIENTS: %w", err)
	}
	if len(clients) == 0 {
		return nil, errors.New("OAUTH_CLIENTS must contain at least one entry")
	}
	cfg.OAuthClients = clients

	iconPath := envStr("ICON_PROFILE", "configs/sizes.icon.yaml")
	if err := loadYAML(iconPath, &cfg.IconProfile); err != nil {
		return nil, fmt.Errorf("load icon profile: %w", err)
	}
	postPath := envStr("POST_PROFILE", "configs/sizes.post.yaml")
	if err := loadYAML(postPath, &cfg.PostProfile); err != nil {
		return nil, fmt.Errorf("load post profile: %w", err)
	}
	return cfg, nil
}

// parseOAuthClients parses "id1:hash1,id2:hash2" into a map of client_id -> argon2id hash.
// Hash is stored in PHC string format (e.g. "$argon2id$v=19$m=...$...").
func parseOAuthClients(s string) (map[string]string, error) {
	out := map[string]string{}
	if s == "" {
		return out, nil
	}
	for _, entry := range strings.Split(s, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		// hash itself contains ":"; split only on the first ":"
		idx := strings.IndexByte(entry, ':')
		if idx < 0 {
			return nil, fmt.Errorf("invalid OAUTH_CLIENTS entry %q (missing :)", entry)
		}
		id := entry[:idx]
		hash := entry[idx+1:]
		if id == "" || hash == "" {
			return nil, fmt.Errorf("invalid OAUTH_CLIENTS entry %q", entry)
		}
		out[id] = hash
	}
	return out, nil
}

func envStr(key, def string) string {
	if v, ok := os.LookupEnv(key); ok {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	if v, ok := os.LookupEnv(key); ok {
		n, err := strconv.Atoi(v)
		if err == nil {
			return n
		}
	}
	return def
}

func loadYAML(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return yaml.Unmarshal(b, v)
}
