// Package portal is the server side of the studio portal: staff accounts, roles, the list of
// games, and the signed calls to each game's gateway. The browser talks only to this package. It
// checks what a person may do, then signs the call with the game's admin key, which never leaves
// the server. See docs/DECISIONS.md, "Studio portal".
package portal

import (
	"slices"
	"time"
)

// Permission is one thing a role allows.
type Permission string

// Permissions. The Manage ones and PermLog act on the whole portal, so they count only when the
// role is held for AllGames.
const (
	PermView        Permission = "game.view"    // tools, activity, players
	PermStop        Permission = "tool.stop"    // stop and start a tool, a player or the game
	PermDraft       Permission = "tool.draft"   // prepare a change
	PermPublish     Permission = "tool.publish" // publish and roll back
	PermRevoke      Permission = "agent.revoke" // cut off a player's agent
	PermManageGames Permission = "games.manage"
	PermManageStaff Permission = "staff.manage"
	PermLog         Permission = "log.view" // the staff action log
)

// AllGames is the access key that covers every game, including ones added later.
const AllGames = "*"

// The ready-made roles.
const (
	RoleAdmin       = "admin"
	RoleTechManager = "tech_manager"
	RoleTeamLead    = "team_lead"
	RoleViewer      = "viewer"
)

var rolePerms = map[string][]Permission{
	RoleAdmin:       {PermView, PermStop, PermDraft, PermPublish, PermRevoke, PermManageGames, PermManageStaff, PermLog},
	RoleTechManager: {PermView, PermStop, PermDraft, PermPublish, PermRevoke},
	RoleTeamLead:    {PermView, PermStop, PermDraft},
	RoleViewer:      {PermView},
}

// Role is a role a studio made itself.
type Role struct {
	ID          string // starts with customRole, so it never equals a ready-made one
	Name        string
	Permissions []Permission
	CreatedAt   time.Time
}

const customRole = "custom-"

// Roles are the studio's own roles by id. The ready-made ones always apply.
type Roles map[string][]Permission

func (r Roles) permissions(role string) []Permission {
	if p, ok := rolePerms[role]; ok {
		return p
	}
	return r[role]
}

func (r Roles) valid(role string) bool {
	_, ready := rolePerms[role]
	_, own := r[role]
	return ready || own
}

// Access maps a game id, or AllGames, to a role.
type Access map[string]string

// Can reports whether the person may do p on game. An unknown role allows nothing.
func (s Staff) Can(p Permission, game string) bool {
	return slices.Contains(s.Roles.permissions(s.Access[AllGames]), p) || (game != AllGames && slices.Contains(s.Roles.permissions(s.Access[game]), p))
}

// CanPortal reports whether the person may do p on the whole portal.
func (s Staff) CanPortal(p Permission) bool { return s.Can(p, AllGames) }

// Permissions lists what the person may do on game, in a fixed order. The browser uses it to
// decide what to show. The server never trusts the browser to have done so.
func (s Staff) Permissions(game string) []Permission {
	out := []Permission{}
	for _, p := range rolePerms[RoleAdmin] {
		if s.Can(p, game) {
			out = append(out, p)
		}
	}
	return out
}

// Covers reports whether the person holds everything a gives. Only then may they give a to
// somebody, or change somebody who has it. Without this rule, managing staff would be a way to
// become an admin.
func (s Staff) Covers(a Access) bool {
	for game, role := range a {
		for _, p := range s.Roles.permissions(role) {
			if !s.Can(p, game) {
				return false
			}
		}
	}
	return true
}

// Knows reports whether every role in a exists.
func (r Roles) Knows(a Access) bool {
	for _, role := range a {
		if !r.valid(role) {
			return false
		}
	}
	return true
}

// Operator is the maker of a link made on the command line.
const Operator = "operator"

// MayStillGive reports whether a link to a that s made is still good. The link alone is enough to
// become that person, so a maker who was blocked, or who has less than the link gives by now, must
// not have one in the drawer.
func (s Staff) MayStillGive(a Access) bool {
	return !s.Disabled && s.CanPortal(PermManageStaff) && s.Covers(a)
}
