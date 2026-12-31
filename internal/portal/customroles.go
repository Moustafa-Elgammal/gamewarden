package portal

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

type roleView struct {
	ID          string       `json:"id"`
	Name        string       `json:"name"`
	Permissions []Permission `json:"permissions"`
	Ready       bool         `json:"ready_made"`
}

var readyMade = []struct{ id, name string }{{RoleAdmin, "Admin"}, {RoleTechManager, "Tech manager"}, {RoleTeamLead, "Team lead"}, {RoleViewer, "Viewer"}}

func (s *server) listRoles(w http.ResponseWriter, r *http.Request, _ Staff) {
	own, err := s.Store.Roles(r.Context())
	if err != nil {
		s.storeErr(w, err)
		return
	}
	out := []roleView{}
	for _, m := range readyMade {
		out = append(out, roleView{m.id, m.name, rolePerms[m.id], true})
	}
	for _, o := range own {
		out = append(out, roleView{o.ID, o.Name, o.Permissions, false})
	}
	reply(w, http.StatusOK, map[string]any{"roles": out})
}

// readRole decodes a role that who may make. It answers for every failure.
func (s *server) readRole(w http.ResponseWriter, r *http.Request, who Staff) (Role, bool) {
	var in struct {
		Name        string       `json:"name"`
		Permissions []Permission `json:"permissions"`
	}
	if !decode(w, r, &in) {
		return Role{}, false
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len(in.Name) > 60 || strings.ContainsFunc(in.Name, unicode.IsControl) ||
		slices.ContainsFunc(readyMade, func(m struct{ id, name string }) bool { return strings.EqualFold(m.name, in.Name) }) {
		invalid(w, "name: 1 to 60 characters, and not the name of a ready-made role")
		return Role{}, false
	}
	// In a fixed order, each once. Without seeing a game nothing else in it can be used.
	perms := []Permission{}
	for _, p := range rolePerms[RoleAdmin] {
		if p == PermView || slices.Contains(in.Permissions, p) {
			perms = append(perms, p)
		}
	}
	for _, p := range in.Permissions {
		if !slices.Contains(perms, p) {
			invalid(w, "permissions: unknown permission "+strconv.Quote(string(p)))
			return Role{}, false
		}
	}
	if !holds(who, perms) {
		fail(w, http.StatusForbidden, "above_you")
		return Role{}, false
	}
	return Role{Name: in.Name, Permissions: perms}, true
}

// holds reports whether who has all of perms for the whole portal. A role can be given for all
// games, so holding them for one game is not enough.
func holds(who Staff, perms []Permission) bool {
	return !slices.ContainsFunc(perms, func(p Permission) bool { return !who.CanPortal(p) })
}

func (s *server) createRole(w http.ResponseWriter, r *http.Request, who Staff) {
	role, ok := s.readRole(w, r, who)
	if !ok {
		return
	}
	role.ID, role.CreatedAt = customRole+NewToken()[:12], s.Now()
	if err := s.Store.CreateRole(r.Context(), role); err != nil {
		s.storeErr(w, err)
		return
	}
	s.record(r.Context(), who, "role.create", "", describeRole(role))
	reply(w, http.StatusCreated, roleView{role.ID, role.Name, role.Permissions, false})
}

func describeRole(r Role) string {
	out := []string{}
	for _, p := range r.Permissions {
		out = append(out, string(p))
	}
	return r.Name + ": " + strings.Join(out, ", ")
}

// ownRole finds the role in the path and refuses one that holds more than who does.
func (s *server) ownRole(w http.ResponseWriter, r *http.Request, who Staff) (string, bool) {
	id := r.PathValue("id")
	perms, ok := who.Roles[id]
	switch {
	case !ok:
		fail(w, http.StatusNotFound, "not_found")
	case !holds(who, perms):
		fail(w, http.StatusForbidden, "above_you")
	default:
		return id, true
	}
	return "", false
}

func (s *server) updateRole(w http.ResponseWriter, r *http.Request, who Staff) {
	id, ok := s.ownRole(w, r, who)
	if !ok {
		return
	}
	role, ok := s.readRole(w, r, who)
	if !ok {
		return
	}
	role.ID = id
	if err := s.Store.UpdateRole(r.Context(), role); err != nil {
		s.storeErr(w, err)
		return
	}
	s.record(r.Context(), who, "role.update", "", describeRole(role))
	reply(w, http.StatusOK, roleView{role.ID, role.Name, role.Permissions, false})
}

func (s *server) deleteRole(w http.ResponseWriter, r *http.Request, who Staff) {
	id, ok := s.ownRole(w, r, who)
	if !ok {
		return
	}
	if err := s.Store.DeleteRole(r.Context(), id); err != nil {
		s.storeErr(w, err)
		return
	}
	s.record(r.Context(), who, "role.delete", "", id)
	w.WriteHeader(http.StatusNoContent)
}
