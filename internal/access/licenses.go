package access

import (
	"io"
	"net/http"

	"spawnpoint/internal/notices"
)

type licenseFile struct {
	Name string `json:"name"`
	Text string `json:"text"`
}

type licenseEntry struct {
	Name    string        `json:"name"`
	Version string        `json:"version"`
	License string        `json:"license"`
	Files   []licenseFile `json:"files"`
}

// licenses serves the third-party notices to any signed-in user.
func (m *Manager) licenses(w http.ResponseWriter, r *http.Request, p Principal) {
	if p.Guest() {
		fail(w, 401, "로그인이 필요합니다")
		return
	}
	if r.Method != "GET" && r.Method != "HEAD" {
		w.Header().Set("Allow", "GET, HEAD")
		fail(w, 405, "허용되지 않는 메서드입니다")
		return
	}
	if r.URL.Query().Get("download") == "1" {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="THIRD_PARTY_NOTICES.txt"`)
		_, _ = io.WriteString(w, notices.Text())
		return
	}
	entries, e := notices.Entries()
	if e != nil {
		fail(w, 500, "라이선스를 불러오지 못했습니다.")
		return
	}
	out := make([]licenseEntry, 0, len(entries))
	for _, entry := range entries {
		v := licenseEntry{Name: entry.Name, Version: entry.Version, License: entry.License, Files: make([]licenseFile, 0, len(entry.Files))}
		for _, f := range entry.Files {
			v.Files = append(v.Files, licenseFile{Name: f.Name, Text: f.Text})
		}
		out = append(out, v)
	}
	send(w, 200, map[string]any{"ok": true, "entries": out})
}
