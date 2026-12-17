package types

import "cosmossdk.io/collections"

var (
	// MinterKey is the key to use for the keeper store.
	MinterKey = collections.NewPrefix(0)
	ParamsKey = collections.NewPrefix(1)

	// Extra emission schedule, set by the v1.9.0 upgrade.
	ExtraEmissionStartTimeKey       = collections.NewPrefix(2)
	ExtraEmissionEndTimeKey         = collections.NewPrefix(3)
	ExtraEmissionCapKey             = collections.NewPrefix(4)
	ExtraEmissionPerBlockCeilingKey = collections.NewPrefix(5)
	ExtraEmissionMintedKey          = collections.NewPrefix(6)
	ExtraEmissionLastBlockTimeKey   = collections.NewPrefix(7)
)

const (
	// ModuleName is the name of the module.
	ModuleName = "mint"

	// StoreKey is the default store key for mint.
	StoreKey = ModuleName
)
