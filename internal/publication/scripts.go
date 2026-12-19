package publication

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
)

// Consent is separate from theme settings: restoring defaults, changing the
// active theme or previewing a draft must never grant executable privileges.
type scriptConsent struct {
	Version int    `json:"version"`
	Nonce   string `json:"nonce"`
	Digest  string `json:"digest"`
}

var ErrScriptConflict = errors.New("脚本或授权状态已变更，请刷新后重新确认")

func (s *Store) scriptState(id, digest string) (bool, string, error) {
	if !templateThemeID.MatchString(id) || len(digest) != 64 {
		return false, "", errors.New("无效的脚本声明")
	}
	var state scriptConsent
	found, err := s.readState("scripts-"+id+".json", &state, &state.Version)
	if err != nil {
		return false, "", err
	}
	if found {
		b, err := hex.DecodeString(state.Digest)
		if state.Nonce == "" || err != nil || (len(b) != 0 && len(b) != 32) {
			return false, "", fmt.Errorf("%w：脚本授权数据无效", ErrInvalidStore)
		}
	}
	rev := sha256.Sum256([]byte(s.dir + "\x00" + id + "\x00" + digest + "\x00" + state.Nonce))
	return state.Digest == digest, hex.EncodeToString(rev[:]), nil
}

func (s *Store) ScriptState(id, digest string) (bool, string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.scriptState(id, digest)
}

func (s *Store) SetScripts(id, digest, revision string, enabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, rev, err := s.scriptState(id, digest)
	if err != nil {
		return err
	}
	if rev != revision {
		return ErrScriptConflict
	}
	state := scriptConsent{Version: schemaVersion, Nonce: rand.Text()}
	if enabled {
		state.Digest = digest
	}
	return s.writeState("scripts-"+id+".json", state)
}
