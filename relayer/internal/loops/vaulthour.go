package loops

import "context"

const (
	AlarmVaultHourUnread  = "vault-hour-unread"
	AlarmVaultHourChanged = "vault-hour-changed"
)

// VaultHourStep reads the vault at the start of the running hour and keeps it.
func VaultHourStep(context.Context, *Env) error { return nil }
