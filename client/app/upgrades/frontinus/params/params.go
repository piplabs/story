// Package params holds the values the v1.9.0 upgrade sets outside its handler.
// It is kept apart from the handler package so evmstaking can read
// NewMaxValidators without an import cycle through the app keepers.
package params

// NewMaxValidators is the active validator set size after the v1.9.0 upgrade.
// It is applied in evmstaking's EndBlock at the fork height, not in the
// handler; see applyDeferredMaxValidatorsChange.
var NewMaxValidators uint32 = 7
