package keeper_test

import (
	"context"
	"testing"
	"time"

	"cosmossdk.io/math"

	abci "github.com/cometbft/cometbft/abci/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"

	minttestutil "github.com/piplabs/story/client/x/mint/testutil"
	"github.com/piplabs/story/client/x/mint/types"
	"github.com/piplabs/story/lib/errors"
	"github.com/piplabs/story/lib/netconf"

	"go.uber.org/mock/gomock"
)

func TestBeginBlocker(t *testing.T) {
	var expectedMintAmount = types.DefaultInflationCalculationFn(context.Background(), types.DefaultParams(), math.LegacyNewDec(0)).TruncateInt()

	tcs := []struct {
		name           string
		setupMocks     func(bk *minttestutil.MockBankKeeper, sk *minttestutil.MockStakingKeeper)
		expectedErr    string
		expectedResult *sdk.Event
	}{
		{
			name: "fail: get singularity height",
			setupMocks: func(bk *minttestutil.MockBankKeeper, sk *minttestutil.MockStakingKeeper) {
				sk.EXPECT().GetSingularityHeight(gomock.Any()).Return(uint64(0), errors.New("failed to get singularity height"))
			},
			expectedErr: "failed to get singularity height",
		},
		{
			name: "pass(skip): no mint before singularity",
			setupMocks: func(bk *minttestutil.MockBankKeeper, sk *minttestutil.MockStakingKeeper) {
				sk.EXPECT().GetSingularityHeight(gomock.Any()).Return(uint64(10), nil)
			},
		},
		{
			name: "fail: mint coins from bank keeper",
			setupMocks: func(bk *minttestutil.MockBankKeeper, sk *minttestutil.MockStakingKeeper) {
				sk.EXPECT().GetSingularityHeight(gomock.Any()).Return(uint64(0), nil)
				bk.EXPECT().MintCoins(gomock.Any(), gomock.Any(), gomock.Any()).Return(errors.New("failed to mint coins"))
			},
			expectedErr: "failed to mint coins",
		},
		{
			name: "fail: add collected fees",
			setupMocks: func(bk *minttestutil.MockBankKeeper, sk *minttestutil.MockStakingKeeper) {
				sk.EXPECT().GetSingularityHeight(gomock.Any()).Return(uint64(0), nil)
				bk.EXPECT().MintCoins(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
				bk.EXPECT().SendCoinsFromModuleToModule(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(errors.New("failed to send coins from module to module"))
			},
			expectedErr: "failed to send coins from module to module",
		},
		{
			name: "pass: mint coins successfully",
			setupMocks: func(bk *minttestutil.MockBankKeeper, sk *minttestutil.MockStakingKeeper) {
				sk.EXPECT().GetSingularityHeight(gomock.Any()).Return(uint64(0), nil)
				bk.EXPECT().MintCoins(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
				bk.EXPECT().SendCoinsFromModuleToModule(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			},
			expectedResult: &sdk.Event{
				Type: types.EventTypeMint,
				Attributes: []abci.EventAttribute{
					{
						Key:   sdk.AttributeKeyAmount,
						Value: expectedMintAmount.String(),
					},
				},
			},
		},
	}

	for _, tc := range tcs {
		t.Run(tc.name, func(t *testing.T) {
			ctx, _, bk, sk, mk := createKeeper(t)

			if tc.setupMocks != nil {
				tc.setupMocks(bk, sk)
			}

			cachedCtx, _ := ctx.CacheContext()

			err := mk.BeginBlocker(cachedCtx, types.DefaultInflationCalculationFn)
			if tc.expectedErr != "" {
				require.ErrorContains(t, err, tc.expectedErr)
			} else {
				require.NoError(t, err)

				if tc.expectedResult != nil {
					ev := cachedCtx.EventManager().Events()[0]
					require.Equal(t, *tc.expectedResult, ev)
				}
			}
		})
	}
}

// testSchedule releases 600,000 units over 600 seconds from t=1000 (1,000 per
// second), at most 3,000 per block.
func testSchedule() types.ExtraEmission {
	return types.ExtraEmission{
		StartTime:       1000,
		EndTime:         1600,
		Cap:             math.NewInt(600_000),
		PerBlockCeiling: math.NewInt(3_000),
		Minted:          math.ZeroInt(),
		LastBlockTime:   1000,
	}
}

// TestBeginBlocker_ExtraEmission covers the extra emission arm. TestChainID
// has Frontinus = 500.
func TestBeginBlocker_ExtraEmission(t *testing.T) {
	const frontinusHeight = int64(500)
	base := types.DefaultInflationCalculationFn(context.Background(), types.DefaultParams(), math.LegacyNewDec(0)).TruncateInt()

	tcs := []struct {
		name       string
		chainID    string
		height     int64
		blockTime  int64
		schedule   *types.ExtraEmission
		wantExtra  int64
		wantMinted int64
		wantEvent  bool
	}{
		{name: "pre-Frontinus ignores a stored schedule", chainID: netconf.TestChainID, height: frontinusHeight - 1,
			blockTime: 1100, schedule: ptr(testSchedule()), wantExtra: 0, wantMinted: 0},
		{name: "Frontinus at start time releases nothing", chainID: netconf.TestChainID, height: frontinusHeight,
			blockTime: 1000, schedule: ptr(testSchedule()), wantExtra: 0, wantMinted: 0, wantEvent: true},
		{name: "one second releases its share", chainID: netconf.TestChainID, height: frontinusHeight + 1,
			blockTime: 1001, schedule: ptr(testSchedule()), wantExtra: 1_000, wantMinted: 1_000, wantEvent: true},
		{name: "a gap pays at most the per-block ceiling", chainID: netconf.TestChainID, height: frontinusHeight + 1,
			blockTime: 1030, schedule: ptr(testSchedule()), wantExtra: 3_000, wantMinted: 3_000, wantEvent: true},
		{name: "release limit binds when ahead of schedule", chainID: netconf.TestChainID, height: frontinusHeight + 2,
			blockTime: 1001, schedule: withMinted(testSchedule(), 1_000), wantExtra: 0, wantMinted: 1_000, wantEvent: true},
		// A lowered cap scales the release limit: 2,500 * 500/600 = 2,083.
		{name: "lowered cap", chainID: netconf.TestChainID, height: frontinusHeight + 2,
			blockTime: 1500, schedule: withCap(testSchedule(), 2_500, 1_000), wantExtra: 1_083, wantMinted: 2_083, wantEvent: true},
		{name: "cap used", chainID: netconf.TestChainID, height: frontinusHeight + 2,
			blockTime: 1500, schedule: withCap(testSchedule(), 2_500, 2_500), wantExtra: 0, wantMinted: 2_500, wantEvent: true},
		{name: "end time reached", chainID: netconf.TestChainID, height: frontinusHeight + 2,
			blockTime: 1600, schedule: ptr(testSchedule()), wantExtra: 0, wantMinted: 0, wantEvent: true},
		{name: "paused by a zero ceiling", chainID: netconf.TestChainID, height: frontinusHeight + 2,
			blockTime: 1100, schedule: withCeiling(testSchedule(), 0), wantExtra: 0, wantMinted: 0, wantEvent: true},
		{name: "Frontinus without a schedule mints base only", chainID: netconf.TestChainID, height: frontinusHeight + 1,
			blockTime: 1100, wantExtra: 0},
		{name: "unknown chain mints base only", chainID: "fictitious-chain", height: 1_000_000,
			blockTime: 1100, schedule: ptr(testSchedule()), wantExtra: 0, wantMinted: 0},
	}

	for _, tc := range tcs {
		t.Run(tc.name, func(t *testing.T) {
			ctx, _, bk, sk, mk := createKeeper(t)
			ctx = ctx.WithChainID(tc.chainID).WithBlockHeight(tc.height).WithBlockTime(time.Unix(tc.blockTime, 0))

			if tc.schedule != nil {
				require.NoError(t, mk.SetExtraEmission(ctx, *tc.schedule))
			}

			sk.EXPECT().GetSingularityHeight(gomock.Any()).Return(uint64(0), nil)
			var minted sdk.Coins
			bk.EXPECT().MintCoins(gomock.Any(), types.ModuleName, gomock.Any()).
				DoAndReturn(func(_ context.Context, _ string, c sdk.Coins) error {
					minted = c
					return nil
				})
			bk.EXPECT().SendCoinsFromModuleToModule(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)

			require.NoError(t, mk.BeginBlocker(ctx, types.DefaultInflationCalculationFn))

			wantTotal := base.AddRaw(tc.wantExtra)
			require.Equal(t, wantTotal.String(), minted.AmountOf(sdk.DefaultBondDenom).String())

			events := ctx.EventManager().Events()
			mintEvent := findEvent(t, events, types.EventTypeMint)
			require.Equal(t, wantTotal.String(), attr(t, mintEvent, sdk.AttributeKeyAmount))

			if tc.schedule == nil {
				_, found, err := mk.GetExtraEmission(ctx)
				require.NoError(t, err)
				require.False(t, found)
				require.False(t, hasEvent(events, types.EventTypeExtraEmission))

				return
			}

			got, found, err := mk.GetExtraEmission(ctx)
			require.NoError(t, err)
			require.True(t, found)
			require.Equal(t, tc.wantMinted, got.Minted.Int64())

			// The previous block time advances only inside the window after Frontinus.
			wantLast := tc.schedule.LastBlockTime
			if tc.wantEvent && tc.blockTime > wantLast && tc.blockTime < tc.schedule.EndTime {
				wantLast = tc.blockTime
			}
			require.Equal(t, wantLast, got.LastBlockTime)

			require.Equal(t, tc.wantEvent, hasEvent(events, types.EventTypeExtraEmission))
			if tc.wantEvent {
				ev := findEvent(t, events, types.EventTypeExtraEmission)
				require.Equal(t, base.String(), attr(t, ev, types.AttributeKeyBase))
				require.Equal(t, math.NewInt(tc.wantExtra).String(), attr(t, ev, types.AttributeKeyExtra))
				require.Equal(t, got.Minted.String(), attr(t, ev, types.AttributeKeyCumulativeExtra))
				require.Equal(t, got.Remaining().String(), attr(t, ev, types.AttributeKeyRemainingExtra))
				require.Equal(t, "1600", attr(t, ev, types.AttributeKeyEndTime))
			}
		})
	}
}

// TestBeginBlocker_ExtraEmissionRun drives consecutive blocks through the
// whole schedule: the cumulative extra never runs ahead of the release limit,
// never exceeds the cap, pays at most the per-block ceiling for a gap and does
// not catch it up afterwards, and stops at the end time.
func TestBeginBlocker_ExtraEmissionRun(t *testing.T) {
	ctx, _, bk, sk, mk := createKeeper(t)
	ctx = ctx.WithChainID(netconf.TestChainID)
	schedule := testSchedule()
	require.NoError(t, mk.SetExtraEmission(ctx, schedule))

	sk.EXPECT().GetSingularityHeight(gomock.Any()).Return(uint64(0), nil).AnyTimes()
	bk.EXPECT().MintCoins(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	bk.EXPECT().SendCoinsFromModuleToModule(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	// Block times: 1 s blocks, two blocks in the same second, a 20 s halt,
	// then 1 s blocks again until past the end time.
	var times []int64
	for ts := int64(1000); ts <= 1100; ts++ {
		times = append(times, ts)
	}
	times = append(times, 1100, 1120)
	for ts := int64(1121); ts <= 1700; ts++ {
		times = append(times, ts)
	}

	height := int64(500)
	prevMinted := math.ZeroInt()
	for _, ts := range times {
		bctx := ctx.WithBlockHeight(height).WithBlockTime(time.Unix(ts, 0))
		require.NoError(t, mk.BeginBlocker(bctx, types.DefaultInflationCalculationFn))
		height++

		got, _, err := mk.GetExtraEmission(bctx)
		require.NoError(t, err)
		extra := got.Minted.Sub(prevMinted)
		prevMinted = got.Minted

		require.True(t, got.Minted.LTE(schedule.Released(ts)), "t=%d minted %s ahead of release", ts, got.Minted)
		require.True(t, got.Minted.LTE(schedule.Cap), "t=%d minted %s over cap", ts, got.Minted)
		require.True(t, extra.LTE(schedule.PerBlockCeiling), "t=%d extra %s over ceiling", ts, extra)
		if ts >= schedule.EndTime {
			require.True(t, extra.IsZero(), "t=%d extra %s after end", ts, extra)
		}
		switch ts {
		case 1120: // first block after the 20 s halt
			require.Equal(t, int64(3_000), extra.Int64())
		case 1121: // no catch-up: back to 1,000 per second
			require.Equal(t, int64(1_000), extra.Int64())
		}
	}

	// 1,000 per second up to t=1599, minus the 17,000 the halt did not pay
	// (20 s, of which the ceiling paid 3 s). The rest of the cap is never minted.
	require.Equal(t, int64(599_000-17_000), prevMinted.Int64())
}

func ptr(e types.ExtraEmission) *types.ExtraEmission { return &e }

func withMinted(e types.ExtraEmission, minted int64) *types.ExtraEmission {
	e.Minted = math.NewInt(minted)
	return &e
}

func withCap(e types.ExtraEmission, capAmt, minted int64) *types.ExtraEmission {
	e.Cap = math.NewInt(capAmt)
	e.Minted = math.NewInt(minted)
	return &e
}

func withCeiling(e types.ExtraEmission, ceiling int64) *types.ExtraEmission {
	e.PerBlockCeiling = math.NewInt(ceiling)
	return &e
}

func hasEvent(events sdk.Events, typ string) bool {
	for _, ev := range events {
		if ev.Type == typ {
			return true
		}
	}

	return false
}

func findEvent(t *testing.T, events sdk.Events, typ string) sdk.Event {
	t.Helper()
	for _, ev := range events {
		if ev.Type == typ {
			return ev
		}
	}
	t.Fatalf("event %q not found", typ)

	return sdk.Event{}
}

func attr(t *testing.T, ev sdk.Event, key string) string {
	t.Helper()
	for _, a := range ev.Attributes {
		if a.Key == key {
			return a.Value
		}
	}
	t.Fatalf("attribute %q not found in event %q", key, ev.Type)

	return ""
}
