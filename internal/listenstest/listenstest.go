// Package listenstest builds listens values for tests.
package listenstest

import "github.com/andrewcgraves/lastfm-stats-discord/internal/listens"

// Account returns the account called name on service. It panics if there is no
// such account, so tests can use it inside literals.
func Account(service listens.Service, name string) listens.Account {
	a, err := listens.NewAccount(service, name)
	if err != nil {
		panic(err)
	}
	return a
}
