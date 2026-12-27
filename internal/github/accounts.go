package github

import (
	"slices"
	"strings"
)

// Accounts are the logins of the GitHub accounts that Omnigrex works for. An
// empty list stands for every account that a GitHub App is installed on.
type Accounts []string

// Allow reports whether Omnigrex works for the account login. GitHub does not
// tell logins apart by case.
func (accounts Accounts) Allow(login string) bool {
	return len(accounts) == 0 || slices.ContainsFunc(accounts, func(account string) bool { return strings.EqualFold(account, login) })
}
