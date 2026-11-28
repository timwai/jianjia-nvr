package platform

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"strings"
)

func putRecordTx(tx *sql.Tx, kind, id string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = tx.Exec("INSERT INTO records(kind,id,data) VALUES(?,?,?) ON CONFLICT(kind,id) DO UPDATE SET data=excluded.data", kind, id, raw)
	return err
}

type deviceOverride struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Removed bool   `json:"removed"`
}

// Overrides affect this recorder only. Removing a device never unbinds it from
// Xiaomi, deletes its recordings, or edits the user's original stream config.
func (s *Server) applyDeviceOverrides() {
	overrides, _ := readAll[deviceOverride](s.store, "device_overrides")
	out := make([]Channel, 0, len(s.channels))
	for _, c := range s.channels {
		removed := false
		for _, v := range overrides {
			if v.ID == c.DeviceID {
				removed = v.Removed
				if v.Name != "" {
					c.Name = v.Name
					if c.Model == "isa.camera.cw501d" {
						if c.Lens == 2 {
							c.Name += " · 镜头 2"
						} else {
							c.Name += " · 镜头 1"
						}
					}
				}
				break
			}
		}
		if !removed {
			out = append(out, c)
			_ = s.store.put("channels", c.ID, c)
		} else {
			_, _ = s.store.db.Exec("DELETE FROM records WHERE kind='channels' AND id=?", c.ID)
		}
	}
	s.channels = out
}

func (s *Server) deviceAPI(w http.ResponseWriter, r *http.Request, parts []string) {
	if len(parts) != 2 || (r.Method != "PUT" && r.Method != "DELETE") {
		bad(w, 405, "请选择要管理的设备")
		return
	}
	s.controlMu.Lock()
	defer s.controlMu.Unlock()
	id := parts[1]
	found := false
	for _, c := range s.channels {
		if c.DeviceID == id {
			found = true
			break
		}
	}
	if !found {
		bad(w, 404, "设备不存在")
		return
	}
	var v deviceOverride
	_ = s.store.get("device_overrides", id, &v)
	v.ID = id
	if r.Method == "PUT" {
		var input struct {
			Name string `json:"name"`
		}
		if body(r, &input) != nil || strings.TrimSpace(input.Name) == "" || len([]rune(input.Name)) > 80 {
			bad(w, 400, "设备名称需为 1～80 个字符")
			return
		}
		v.Name = strings.TrimSpace(input.Name)
	} else {
		v.Removed = true
	}
	policies, _ := readAll[Policy](s.store, "policies")
	tx, err := s.store.db.Begin()
	if err != nil {
		bad(w, 500, "设备保存失败")
		return
	}
	defer tx.Rollback()
	if err = putRecordTx(tx, "device_overrides", id, v); err != nil {
		bad(w, 500, "设备保存失败")
		return
	}
	if v.Removed {
		for _, c := range s.channels {
			if c.DeviceID == id {
				for _, p := range policies {
					if p.ID == c.ID {
						p.Enabled = false
						if err = putRecordTx(tx, "policies", p.ID, p); err != nil {
							bad(w, 500, "录像策略保存失败")
							return
						}
					}
				}
			}
		}
	}
	if tx.Commit() != nil {
		bad(w, 500, "设备保存失败")
		return
	}
	if v.Removed {
		s.runMu.Lock()
		for _, c := range s.channels {
			if c.DeviceID == id && s.runs[c.ID] != nil {
				s.runs[c.ID]()
			}
		}
		s.runMu.Unlock()
	}
	s.applyDeviceOverrides()
	jsonResponse(w, map[string]bool{"ok": true})
}
