// Package roles lists the roles factory-hub registers with homeauth on
// every boot (see cmd/factory-hub/main.go's registerWithHomeauth, which
// uses authclient to perform the full-sync POST /services/register call).
// homeauth owns role grants end to end — an admin grants them from
// homeauth's own admin console, not from anything in this app.
package roles

const (
	User  = "user"  // may sign in to the web UI
	Admin = "admin" // reserved for future admin-only pages; gates nothing yet
)

// All lists every role factory-hub understands, in registration order.
// POST /services/register is a full sync: this list replaces whatever
// homeauth currently has on file for this service_key.
var All = []string{User, Admin}
