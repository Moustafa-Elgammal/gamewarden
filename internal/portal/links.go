package portal

import (
	"net/http"
	"slices"
	"time"
)

// inviteID names an open invite. Neither the code in the link nor its stored hash can be made from it.
func inviteID(hash string) string { return Hash("invite-id\x00" + hash)[:16] }

type inviteView struct {
	ID      string    `json:"id"`
	Access  Access    `json:"access"`
	By      string    `json:"by"`
	Expires time.Time `json:"expires"`
	Works   bool      `json:"works"`
}

type resetView struct {
	Staff   string    `json:"staff"`
	Login   string    `json:"login"`
	By      string    `json:"by"`
	Expires time.Time `json:"expires"`
	Works   bool      `json:"works"`
}

// listLinks lists the open links that who may give themselves, and counts the others.
func (s *server) listLinks(w http.ResponseWriter, r *http.Request, who Staff) {
	invites, err := s.Store.ListInvites(r.Context(), s.Now())
	if err != nil {
		s.storeErr(w, err)
		return
	}
	resets, err := s.Store.ListResets(r.Context(), s.Now())
	if err != nil {
		s.storeErr(w, err)
		return
	}
	all, err := s.Store.ListStaff(r.Context())
	if err != nil {
		s.storeErr(w, err)
		return
	}
	people := map[string]Staff{Operator: {Identity: Identity{Login: Operator}}}
	for _, p := range all {
		p.Roles = who.Roles
		people[p.ID] = p
	}
	works := func(maker string, a Access) bool { return maker == Operator || people[maker].MayStillGive(a) }
	hidden := 0
	outInvites, outResets := []inviteView{}, []resetView{}
	for _, inv := range invites {
		if !who.Covers(inv.Access) {
			hidden++
			continue
		}
		outInvites = append(outInvites, inviteView{inviteID(inv.Hash), inv.Access, people[inv.CreatedBy].Login, inv.Expires, works(inv.CreatedBy, inv.Access)})
	}
	for _, l := range resets {
		p := people[l.StaffID]
		if !who.Covers(p.Access) {
			hidden++
			continue
		}
		outResets = append(outResets, resetView{p.ID, p.Login, people[l.CreatedBy].Login, l.Expires, !p.Disabled && works(l.CreatedBy, p.Access)})
	}
	reply(w, http.StatusOK, map[string]any{"invites": outInvites, "resets": outResets, "hidden": hidden})
}

func (s *server) cancelInvite(w http.ResponseWriter, r *http.Request, who Staff) {
	all, err := s.Store.ListInvites(r.Context(), s.Now())
	if err != nil {
		s.storeErr(w, err)
		return
	}
	i := slices.IndexFunc(all, func(inv Invite) bool { return inviteID(inv.Hash) == r.PathValue("id") })
	if i < 0 {
		fail(w, http.StatusNotFound, "not_found")
		return
	}
	if err := s.Store.DeleteInvite(r.Context(), who.ID, all[i].Hash); err != nil {
		s.storeErr(w, err)
		return
	}
	s.record(r.Context(), who, "staff.invite_cancel", "", "access "+describe(all[i].Access))
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) cancelReset(w http.ResponseWriter, r *http.Request, who Staff) {
	target, ok := s.target(w, r, who)
	if !ok {
		return
	}
	if err := s.Store.DeleteReset(r.Context(), who.ID, target.ID); err != nil {
		s.storeErr(w, err)
		return
	}
	s.record(r.Context(), who, "staff.reset_cancel", "", "for "+target.Login)
	w.WriteHeader(http.StatusNoContent)
}
