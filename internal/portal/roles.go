// Package portal is the server side of the studio portal: staff accounts, roles, the list of
// games, and the signed calls to each game's gateway. The browser talks only to this package. It
// checks what a person may do, then signs the call with the game's admin key, which never leaves
// the server. See docs/DECISIONS.md, "Studio portal".
package portal

import "slices"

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

// ValidRole reports whether name is a known role.
func ValidRole(name string) bool { _, ok := rolePerms[name]; return ok }

// Access maps a game id, or AllGames, to a role name.
type Access map[string]string

// Can reports whether the access allows p on game. An unknown role allows nothing.
func (a Access) Can(p Permission, game string) bool {
	return slices.Contains(rolePerms[a[AllGames]], p) || (game != AllGames && slices.Contains(rolePerms[a[game]], p))
}

// CanPortal reports whether the access allows p on the whole portal.
func (a Access) CanPortal(p Permission) bool { return a.Can(p, AllGames) }

// Permissions lists what the access allows on game, in a fixed order. The browser uses it to
// decide what to show. The server never trusts the browser to have done so.
func (a Access) Permissions(game string) []Permission {
	out := []Permission{}
	for _, p := range rolePerms[RoleAdmin] {
		if a.Can(p, game) {
			out = append(out, p)
		}
	}
	return out
}
