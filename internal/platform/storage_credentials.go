package platform

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// Secret input is intentionally separate from Library: public state, SQLite
// snapshots and recovery manifests must never contain storage passwords/keys.
type libraryInput struct {
	Library
	Password          string `json:"password"`
	SecretKey         string `json:"secret_key"`
	SessionToken      string `json:"session_token"`
	ClearSessionToken bool   `json:"clear_session_token"`
}

func storageCredentialRef(id string) string { return "library:" + id }

func (s *Server) storageCredentialPath(id string) string {
	return filepath.Join(s.cfg.DataDir, "identity", "storage", id+".json")
}

func (s *Server) publicLibrary(l Library) Library {
	l.Identity = ""
	if remoteLibrary(l) {
		if c, err := s.storageCredential(l); err == nil {
			if l.Type == "webdav" || l.Type == "smb" {
				l.Username = c.Username
			} else {
				l.AccessKey, l.HasSessionToken = c.AccessKey, c.SessionToken != ""
			}
		}
	}
	return l
}

func (s *Server) storageCredential(l Library) (Credential, error) {
	if l.CredentialRef != storageCredentialRef(l.ID) {
		if c, ok := s.cfg.Credentials[l.CredentialRef]; ok {
			return c, nil
		}
		return Credential{}, errors.New("录像库凭据不可用，请在页面重新填写")
	}
	if validateID(l.ID) != nil {
		return Credential{}, errors.New("录像库标识无效")
	}
	raw, err := os.ReadFile(s.storageCredentialPath(l.ID))
	var c Credential
	if err != nil || len(raw) > 64<<10 || json.Unmarshal(raw, &c) != nil {
		return c, errors.New("录像库凭据不可用，请在页面重新填写")
	}
	return c, nil
}

func (s *Server) prepareStorageCredential(l *Library, input libraryInput) (*Credential, error) {
	if !remoteLibrary(*l) {
		l.CredentialRef, l.Username, l.AccessKey = "", "", ""
		l.HasSessionToken = false
		return nil, nil
	}
	c, oldErr := s.storageCredential(*l)
	if len(input.Password) > 8192 || len(input.SecretKey) > 8192 || len(input.SessionToken) > 32768 || len(l.Username) > 1024 || len(l.AccessKey) > 1024 {
		return nil, errors.New("录像库账号或密钥过长")
	}
	managed := l.CredentialRef == storageCredentialRef(l.ID)
	if l.Type == "webdav" || l.Type == "smb" {
		l.Username = strings.TrimSpace(l.Username)
		if l.Username != "" {
			if oldErr == nil && l.Username != c.Username && input.Password == "" {
				return nil, errors.New("更换存储库用户名时请同时填写密码")
			}
			c.Username = l.Username
			managed = true
		}
		if input.Password != "" {
			c.Password = input.Password
			managed = true
		}
		if c.Username == "" || c.Password == "" || strings.Contains(c.Username, ":") {
			return nil, errors.New("请填写存储库用户名和密码；编辑时密码留空可保留原值")
		}
		c.AccessKey, c.SecretKey, c.SessionToken = "", "", ""
		l.Username, l.AccessKey, l.HasSessionToken = c.Username, "", false
	} else {
		l.AccessKey = strings.TrimSpace(l.AccessKey)
		if l.AccessKey != "" {
			if oldErr == nil && l.AccessKey != c.AccessKey && input.SecretKey == "" {
				return nil, errors.New("更换 Access Key 时请同时填写 Secret Key")
			}
			if l.AccessKey != c.AccessKey {
				c.SessionToken = ""
			}
			c.AccessKey = l.AccessKey
			managed = true
		}
		if input.SecretKey != "" {
			c.SecretKey = input.SecretKey
			managed = true
		}
		if input.SessionToken != "" {
			c.SessionToken = input.SessionToken
			managed = true
		}
		if input.ClearSessionToken {
			c.SessionToken = ""
			managed = true
		}
		if c.AccessKey == "" || c.SecretKey == "" {
			return nil, errors.New("请填写 Access Key 和 Secret Key；编辑时密钥留空可保留原值")
		}
		c.Username, c.Password = "", ""
		l.AccessKey, l.Username, l.HasSessionToken = c.AccessKey, "", c.SessionToken != ""
	}
	if !managed {
		if oldErr != nil {
			return nil, oldErr
		}
		return nil, nil
	}
	if raw, err := json.Marshal(c); err != nil || len(raw) > 64<<10 {
		return nil, errors.New("录像库凭据过长")
	}
	l.CredentialRef = storageCredentialRef(l.ID)
	return &c, nil
}

func (s *Server) storeLibrary(l Library, credential *Credential) error {
	name := s.storageCredentialPath(l.ID)
	var previous Credential
	hadPrevious := false
	if credential != nil {
		if raw, err := os.ReadFile(name); err == nil {
			if json.Unmarshal(raw, &previous) != nil {
				return errors.New("原录像库凭据损坏")
			}
			hadPrevious = true
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := atomicJSON(name, credential); err != nil {
			return err
		}
	}
	if err := s.store.put("libraries", l.ID, l); err != nil {
		if credential != nil {
			if hadPrevious {
				_ = atomicJSON(name, previous)
			} else {
				_ = os.Remove(name)
			}
		}
		return err
	}
	if l.CredentialRef != storageCredentialRef(l.ID) {
		_ = os.Remove(name)
	}
	return nil
}
