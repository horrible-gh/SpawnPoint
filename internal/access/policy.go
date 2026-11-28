package access

// A per-user rule takes precedence over group membership rules, including an
// explicit per-user deny. Within group membership rules, explicit deny wins.
// Process exceptions replace only the named subject's inherited rule.
func groupGrant(u *User, g *ProcessGroup, overrides map[string]Grant) (Grant, string) {
	if !active(u) || g == nil {
		return Grant{}, "기본 거부"
	}
	if admin(u) {
		return Grant{Level: 3, Create: true, Remove: true}, "관리자 전체 권한"
	}
	rules := map[string]Grant{}
	for k, v := range g.Rules {
		rules[k] = v
	}
	for k, v := range overrides {
		rules[k] = v
	}
	var out Grant
	source := "기본 거부 · 허용 규칙 없음"
	if r, ok := rules["u:"+u.ID]; ok {
		out = r
		source = "사용자 직접 설정"
	} else {
		for _, id := range u.Groups {
			if r, ok := rules["g:"+id]; ok {
				if r.Level == 0 {
					return Grant{}, "사용자 그룹의 명시적 거부"
				}
				if r.Level > out.Level {
					out.Level = r.Level
				}
				out.Create = out.Create || r.Create
				out.Remove = out.Remove || r.Remove
				source = "사용자 그룹 상속"
			}
		}
	}
	if u.Role == "viewer" && out.Level > 1 {
		out.Level = 1
	}
	out.Create = out.Create && out.Level > 0 && (u.Role == "developer" || u.Role == "manager")
	out.Remove = out.Remove && out.Level > 0 && u.Role == "manager"
	return out, source
}
func evaluate(s *State, u *User, id string, specificAccount bool) Capabilities {
	p := s.meta(id)
	g := s.group(p.PG)
	if g == nil {
		return Capabilities{Source: "그룹 없음"}
	}
	if u == nil {
		public := g.Guest
		if p.Guest != nil {
			public = *p.Guest
		}
		v := s.Settings.Guest && public
		return Capabilities{View: v, Logs: v && s.Settings.GuestLogs, Source: "공개 상태 조회"}
	}
	if !active(u) {
		return Capabilities{Source: "정지된 계정"}
	}
	if admin(u) {
		return Capabilities{Level: 3, Raw: 3, View: true, Logs: true, Run: true, Edit: true, Create: true, Remove: true, Source: "관리자 전체 권한"}
	}
	grant, source := groupGrant(u, g, p.Overrides)
	base, _ := groupGrant(u, g, nil)
	// Editing delegates the existing execution identity. Administrators opt in by
	// clearing protection; the account and credentials remain administrator-only.
	protected := s.processProtected(id, specificAccount)
	if protected && (grant.Level >= 3 || grant.Remove) {
		source += " · 편집·삭제 보호"
	}
	return Capabilities{Level: grant.Level, Raw: grant.Level, View: grant.Level >= 1, Logs: grant.Level >= 1, Run: grant.Level >= 2, Edit: grant.Level >= 3 && !protected, Create: base.Create, Remove: grant.Remove && !protected, Source: source}
}
func (m *Manager) capabilities(p Principal, id string, specific bool) Capabilities {
	c := evaluate(&m.state, m.state.user(p.UserID), id, specific)
	if p.Token != nil {
		t := p.Token
		if m.state.meta(id).PG != t.Scope {
			return Capabilities{Source: "토큰 범위 밖"}
		}
		c.Level = min(c.Level, t.Level)
		c.View = c.View && t.Level >= 1
		c.Logs = c.Logs && t.Level >= 1
		c.Run = c.Run && t.Level >= 2
		c.Edit = c.Edit && t.Level >= 3 && !m.state.processProtected(id, specific)
		c.Create = c.Create && t.Create
		c.Remove = false
	}
	return c
}
func (m *Manager) mayCreate(p Principal, gid string) bool {
	u := m.state.user(p.UserID)
	g := m.state.group(gid)
	if !active(u) || g == nil {
		return false
	}
	grant, _ := groupGrant(u, g, nil)
	yes := admin(u) || grant.Create
	if p.Token != nil {
		yes = yes && p.Token.Scope == gid && p.Token.Create && p.Token.Level >= 3 && (u.Role == "developer" || u.Role == "manager" || u.Role == "admin")
	}
	return yes
}
