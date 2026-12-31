package oidc

// SetMaxUsed makes the replay cache small.
func (f *Flow) SetMaxUsed(n int) { f.maxUsed = n }
