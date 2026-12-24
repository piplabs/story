package types

// Minting module event types.
const (
	EventTypeMint          = ModuleName
	EventTypeExtraEmission = "extra_emission"

	AttributeKeyBase            = "base"
	AttributeKeyExtra           = "extra"
	AttributeKeyCumulativeExtra = "cumulative_extra"
	AttributeKeyRemainingExtra  = "remaining_extra"
	AttributeKeyEndTime         = "end_time"
)
