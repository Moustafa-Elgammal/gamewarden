package portal

import "time"

// TOTPForTest is what an authenticator app shows at a moment.
func TOTPForTest(secret []byte, at time.Time) string { return totp(secret, at.Unix()/stepSeconds) }
