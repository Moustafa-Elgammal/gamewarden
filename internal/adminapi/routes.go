package adminapi

// Routes lists the routes Handler serves. docs/openapi/studio.yaml is checked against it.
var Routes = []string{
	"GET /v1/studio/admin/grants",
	"DELETE /v1/studio/admin/grants/{id}",
	"GET /v1/studio/admin/players",
	"GET /v1/studio/admin/relay/clients",
	"GET /v1/studio/admin/usage",
	"GET /v1/studio/admin/economy",
	"GET /v1/studio/admin/player-groups",
	"GET /v1/studio/admin/agent-players",
	"POST /v1/studio/admin/limits/preview",
}
