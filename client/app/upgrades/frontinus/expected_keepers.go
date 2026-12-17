package frontinus

import (
	"context"

	sdk "github.com/cosmos/cosmos-sdk/types"
	dtypes "github.com/cosmos/cosmos-sdk/x/distribution/types"
	stypes "github.com/cosmos/cosmos-sdk/x/staking/types"

	minttypes "github.com/piplabs/story/client/x/mint/types"
)

// StakingKeeper is the subset of staking keeper methods used by the v1.9.0
// upgrade handler. The real *stakingkeeper.Keeper satisfies this interface.
type StakingKeeper interface {
	GetParams(ctx context.Context) (stypes.Params, error)
	SetParams(ctx context.Context, params stypes.Params) error

	GetAllValidators(ctx context.Context) ([]stypes.Validator, error)
	SetValidator(ctx context.Context, val stypes.Validator) error

	GetValidatorDelegations(ctx context.Context, valAddr sdk.ValAddress) ([]stypes.Delegation, error)
	SetDelegation(ctx context.Context, del stypes.Delegation) error

	GetAllPeriodDelegationsByDelAndValAddr(
		ctx context.Context,
		delAddr sdk.AccAddress,
		valAddr sdk.ValAddress,
	) ([]stypes.PeriodDelegation, error)
	SetPeriodDelegation(
		ctx context.Context,
		delAddr sdk.AccAddress,
		valAddr sdk.ValAddress,
		pd stypes.PeriodDelegation,
	) error
}

// DistributionKeeper is the subset of distribution keeper methods used by the
// v1.9.0 upgrade handler.
type DistributionKeeper interface {
	WithdrawValidatorCommission(
		ctx context.Context,
		valAddr sdk.ValAddress,
	) (sdk.Coins, error)

	WithdrawDelegationRewards(
		ctx context.Context,
		delAddr sdk.AccAddress,
		valAddr sdk.ValAddress,
	) (sdk.Coins, error)

	GetValidatorOutstandingRewards(
		ctx context.Context,
		valAddr sdk.ValAddress,
	) (dtypes.ValidatorOutstandingRewards, error)
	SetValidatorOutstandingRewards(
		ctx context.Context,
		valAddr sdk.ValAddress,
		rewards dtypes.ValidatorOutstandingRewards,
	) error

	GetValidatorAccumulatedCommission(
		ctx context.Context,
		valAddr sdk.ValAddress,
	) (dtypes.ValidatorAccumulatedCommission, error)
	SetValidatorAccumulatedCommission(
		ctx context.Context,
		valAddr sdk.ValAddress,
		commission dtypes.ValidatorAccumulatedCommission,
	) error

	GetValidatorCurrentRewards(
		ctx context.Context,
		valAddr sdk.ValAddress,
	) (dtypes.ValidatorCurrentRewards, error)
	SetValidatorCurrentRewards(
		ctx context.Context,
		valAddr sdk.ValAddress,
		rewards dtypes.ValidatorCurrentRewards,
	) error

	GetFeePool(ctx context.Context) (dtypes.FeePool, error)
	SetFeePool(ctx context.Context, feePool dtypes.FeePool) error

	GetDelegatorStartingInfo(
		ctx context.Context,
		valAddr sdk.ValAddress,
		delAddr sdk.AccAddress,
	) (dtypes.DelegatorStartingInfo, error)
	SetDelegatorStartingInfo(
		ctx context.Context,
		valAddr sdk.ValAddress,
		delAddr sdk.AccAddress,
		info dtypes.DelegatorStartingInfo,
	) error
}

// MintKeeper is the subset of mint keeper methods used by the v1.9.0 upgrade
// handler.
type MintKeeper interface {
	GetParams(ctx context.Context) (minttypes.Params, error)
	GetExtraEmission(ctx context.Context) (minttypes.ExtraEmission, bool, error)
	SetExtraEmission(ctx context.Context, e minttypes.ExtraEmission) error
}
