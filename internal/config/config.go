package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"obblog/internal/account"
	"obblog/internal/gitsync"
)

const Version = 2
const maxConfigSize = 64 << 10

type Config struct {
	Version int    `json:"version"`
	Vault   string `json:"vault"`
	// Git records an active checkout. A missing repository must enter recovery,
	// not silently switch the vault to local saves.
	Git          bool                `json:"git"`
	SecureCookie bool                `json:"secureCookie"`
	PasswordHash string              `json:"passwordHash"`
	Credentials  gitsync.Credentials `json:"gitCredentials,omitzero"`
}

func Load(dir string) (*Config, error) {
	name := filepath.Join(dir, "config.json")
	info, err := os.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("配置必须是普通文件，不能使用符号链接")
	}
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxConfigSize+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxConfigSize {
		return nil, errors.New("配置文件超出大小限制")
	}
	// Check the version before strict field decoding: old files may contain
	// removed fields, and must be reported as unsupported rather than corrupt.
	var header struct {
		Version      int   `json:"version"`
		Git          *bool `json:"git"`
		SecureCookie *bool `json:"secureCookie"`
	}
	if err := json.Unmarshal(raw, &header); err != nil {
		return nil, errors.New("配置文件损坏，请恢复备份")
	}
	if header.Version != Version {
		return nil, fmt.Errorf("不支持的配置版本 %d，仅支持版本 %d", header.Version, Version)
	}
	var c Config
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&c); err != nil || header.Git == nil || header.SecureCookie == nil || !c.valid() {
		return nil, errors.New("配置文件无效")
	}
	return &c, nil
}

func (c *Config) valid() bool {
	return c != nil && c.Version == Version && filepath.IsAbs(c.Vault) && account.Valid(c.PasswordHash)
}

// First install uses an exclusive hard link; subsequent changes use atomic
// replacement. A failed write leaves the previous configuration intact.
func Save(dir string, c *Config, initial bool) error {
	if !c.valid() {
		return errors.New("配置无效")
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	if len(b)+1 > maxConfigSize {
		return errors.New("配置文件超出大小限制")
	}
	f, err := os.CreateTemp(dir, ".config-*.tmp")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	defer f.Close()
	if err = f.Chmod(0600); err != nil {
		return err
	}
	if _, err = f.Write(append(b, '\n')); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	target := filepath.Join(dir, "config.json")
	if initial {
		return os.Link(name, target)
	}
	return os.Rename(name, target)
}
