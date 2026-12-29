// Package password holds the password policy of the server: which passwords a user
// can choose, how long a password is valid and how many old ones stay forbidden.
//
//	policy := &password.Policy{Enabled: true, MinLength: 12, RequireDigit: true}
//	if err := policy.Validate("short"); err != nil {
//	    // The password breaks a rule of the policy.
//	}
//
// The backend applies the policy to each change of a password and to each login. The
// lock after failed logins is not a part of the policy. It is in the backend too.
package password
