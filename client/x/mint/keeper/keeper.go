//nolint:revive // just use interface{}
package keeper

import (
	"context"
	"fmt"

	"cosmossdk.io/collections"
	storetypes "cosmossdk.io/core/store"
	"cosmossdk.io/log"
	"cosmossdk.io/math"

	"github.com/cosmos/cosmos-sdk/codec"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/piplabs/story/client/x/mint/types"
)

// Keeper of the mint store.
type Keeper struct {
	cdc              codec.BinaryCodec
	storeService     storetypes.KVStoreService
	stakingKeeper    types.StakingKeeper
	bankKeeper       types.BankKeeper
	feeCollectorName string

	Schema collections.Schema
	Params collections.Item[types.Params]

	ExtraEmissionStartTime       collections.Item[int64]
	ExtraEmissionEndTime         collections.Item[int64]
	ExtraEmissionCap             collections.Item[math.Int]
	ExtraEmissionPerBlockCeiling collections.Item[math.Int]
	ExtraEmissionMinted          collections.Item[math.Int]
	ExtraEmissionLastBlockTime   collections.Item[int64]
}

// NewKeeper creates a new mint Keeper instance.
func NewKeeper(
	cdc codec.BinaryCodec,
	storeService storetypes.KVStoreService,
	sk types.StakingKeeper,
	ak types.AccountKeeper,
	bk types.BankKeeper,
	feeCollectorName string,
) Keeper {
	// ensure mint module account is set
	if addr := ak.GetModuleAddress(types.ModuleName); addr == nil {
		panic(fmt.Sprintf("the x/%s module account has not been set", types.ModuleName))
	}

	sb := collections.NewSchemaBuilder(storeService)
	k := Keeper{
		cdc:              cdc,
		storeService:     storeService,
		stakingKeeper:    sk,
		bankKeeper:       bk,
		feeCollectorName: feeCollectorName,
		Params:           collections.NewItem(sb, types.ParamsKey, "params", codec.CollValue[types.Params](cdc)),
		ExtraEmissionStartTime: collections.NewItem(
			sb, types.ExtraEmissionStartTimeKey, "extra_emission_start_time", collections.Int64Value),
		ExtraEmissionEndTime: collections.NewItem(
			sb, types.ExtraEmissionEndTimeKey, "extra_emission_end_time", collections.Int64Value),
		ExtraEmissionCap: collections.NewItem(
			sb, types.ExtraEmissionCapKey, "extra_emission_cap", sdk.IntValue),
		ExtraEmissionPerBlockCeiling: collections.NewItem(
			sb, types.ExtraEmissionPerBlockCeilingKey, "extra_emission_per_block_ceiling", sdk.IntValue),
		ExtraEmissionMinted: collections.NewItem(
			sb, types.ExtraEmissionMintedKey, "extra_emission_minted", sdk.IntValue),
		ExtraEmissionLastBlockTime: collections.NewItem(
			sb, types.ExtraEmissionLastBlockTimeKey, "extra_emission_last_block_time", collections.Int64Value),
	}

	schema, err := sb.Build()
	if err != nil {
		panic(err)
	}

	k.Schema = schema

	return k
}

// Logger returns a module-specific logger.
func (k Keeper) Logger(ctx context.Context) log.Logger {
	sdkCtx := sdk.UnwrapSDKContext(ctx)
	return sdkCtx.Logger().With("module", "x/"+types.ModuleName)
}

// StakingTokenSupply implements an alias call to the underlying staking keeper's
// StakingTokenSupply to be used in BeginBlocker.
func (k Keeper) StakingTokenSupply(ctx context.Context) (math.Int, error) {
	return k.stakingKeeper.StakingTokenSupply(ctx)
}

// BondedRatio implements an alias call to the underlying staking keeper's
// BondedRatio to be used in BeginBlocker.
func (k Keeper) BondedRatio(ctx context.Context) (math.LegacyDec, error) {
	return k.stakingKeeper.BondedRatio(ctx)
}

// MintCoins implements an alias call to the underlying supply keeper's
// MintCoins to be used in BeginBlocker.
func (k Keeper) MintCoins(ctx context.Context, newCoins sdk.Coins) error {
	if newCoins.Empty() {
		// skip as no coins need to be minted
		return nil
	}

	return k.bankKeeper.MintCoins(ctx, types.ModuleName, newCoins)
}

// AddCollectedFees implements an alias call to the underlying supply keeper's
// AddCollectedFees to be used in BeginBlocker.
func (k Keeper) AddCollectedFees(ctx context.Context, fees sdk.Coins) error {
	return k.bankKeeper.SendCoinsFromModuleToModule(ctx, types.ModuleName, k.feeCollectorName, fees)
}
