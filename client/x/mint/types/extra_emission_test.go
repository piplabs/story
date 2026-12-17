package types_test

import (
	"math/rand"
	"testing"

	"cosmossdk.io/math"
	"github.com/stretchr/testify/require"

	"github.com/piplabs/story/client/x/mint/types"
)

func schedule() types.ExtraEmission {
	return types.ExtraEmission{
		StartTime:       1000,
		EndTime:         1600,
		Cap:             math.NewInt(600_000),
		PerBlockCeiling: math.NewInt(3_000),
		Minted:          math.ZeroInt(),
		LastBlockTime:   1000,
	}
}

func TestExtraEmission_Validate(t *testing.T) {
	require.NoError(t, schedule().Validate())

	for _, tc := range []struct {
		name   string
		mutate func(*types.ExtraEmission)
		want   string
	}{
		{"zero start", func(e *types.ExtraEmission) { e.StartTime = 0 }, "start time must be positive"},
		{"end before start", func(e *types.ExtraEmission) { e.EndTime = e.StartTime }, "end time must be after"},
		{"nil cap", func(e *types.ExtraEmission) { e.Cap = math.Int{} }, "cap must not be negative"},
		{"negative cap", func(e *types.ExtraEmission) { e.Cap = math.NewInt(-1) }, "cap must not be negative"},
		{"nil ceiling", func(e *types.ExtraEmission) { e.PerBlockCeiling = math.Int{} }, "ceiling must not be negative"},
		{"negative ceiling", func(e *types.ExtraEmission) { e.PerBlockCeiling = math.NewInt(-1) }, "ceiling must not be negative"},
		{"nil minted", func(e *types.ExtraEmission) { e.Minted = math.Int{} }, "minted must not be negative"},
		{"negative minted", func(e *types.ExtraEmission) { e.Minted = math.NewInt(-1) }, "minted must not be negative"},
		{"last block before start", func(e *types.ExtraEmission) { e.LastBlockTime = e.StartTime - 1 }, "last block time is before start"},
		{"minted over cap", func(e *types.ExtraEmission) { e.Minted = e.Cap.AddRaw(1) }, "minted exceeds cap"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := schedule()
			tc.mutate(&e)
			require.ErrorContains(t, e.Validate(), tc.want)
		})
	}
}

func TestExtraEmission_Released(t *testing.T) {
	e := schedule()
	for _, tc := range []struct {
		blockTime int64
		want      int64
	}{
		{0, 0},
		{999, 0},
		{1000, 0},
		{1001, 1_000},
		{1300, 300_000},
		{1599, 599_000},
		{1600, 600_000},
		{9999, 600_000},
	} {
		require.Equal(t, tc.want, e.Released(tc.blockTime).Int64(), "t=%d", tc.blockTime)
	}
}

func TestExtraEmission_NextAmount(t *testing.T) {
	for _, tc := range []struct {
		name      string
		mutate    func(*types.ExtraEmission)
		blockTime int64
		want      int64
	}{
		{"before start", nil, 999, 0},
		{"at start", nil, 1000, 0},
		{"release limit", nil, 1002, 2_000},
		{"ceiling", nil, 1010, 3_000},
		{"ahead of release", func(e *types.ExtraEmission) { e.Minted = math.NewInt(5_000) }, 1004, 0},
		{"remaining cap", func(e *types.ExtraEmission) { e.Minted = math.NewInt(598_500) }, 1599, 500},
		{"one second since the last block", func(e *types.ExtraEmission) {
			e.LastBlockTime, e.Minted = 1100, math.NewInt(100_000)
		}, 1101, 1_000},
		{"gap since the last block hits the ceiling", func(e *types.ExtraEmission) {
			e.LastBlockTime, e.Minted = 1100, math.NewInt(100_000)
		}, 1150, 3_000},
		{"behind schedule is not caught up", func(e *types.ExtraEmission) {
			e.LastBlockTime, e.Minted = 1500, math.NewInt(100_000)
		}, 1501, 1_000},
		{"same second as the last block", func(e *types.ExtraEmission) {
			e.LastBlockTime, e.Minted = 1100, math.NewInt(100_000)
		}, 1100, 0},
		{"cap used", func(e *types.ExtraEmission) { e.Minted = e.Cap }, 1599, 0},
		{"at end", nil, 1600, 0},
		{"after end", nil, 2000, 0},
		{"paused", func(e *types.ExtraEmission) { e.PerBlockCeiling = math.ZeroInt() }, 1100, 0},
		{"zero cap", func(e *types.ExtraEmission) { e.Cap = math.ZeroInt() }, 1100, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := schedule()
			if tc.mutate != nil {
				tc.mutate(&e)
			}
			require.Equal(t, tc.want, e.NextAmount(tc.blockTime).Int64())
		})
	}
}

func TestExtraEmission_RemainingAndActive(t *testing.T) {
	e := schedule()
	e.Minted = math.NewInt(100)
	require.Equal(t, int64(599_900), e.Remaining().Int64())
	require.True(t, e.Active(1000))
	require.True(t, e.Active(1599))
	require.False(t, e.Active(999))
	require.False(t, e.Active(1600))

	e.Minted = e.Cap
	require.True(t, e.Remaining().IsZero())
	require.False(t, e.Active(1100))
}

// Production scale: the 373,189,174 DATA cap in gwei over ~382 days does not
// overflow and releases the whole cap at the end time.
func TestExtraEmission_ProductionScale(t *testing.T) {
	capAmt := math.NewInt(373_189_174).Mul(math.NewInt(1_000_000_000))
	e := types.ExtraEmission{
		StartTime:       1_797_292_800, // 2026-12-15T00:00:00Z
		EndTime:         1_830_297_600, // 2028-01-01T00:00:00Z
		Cap:             capAmt,
		PerBlockCeiling: capAmt,
		Minted:          math.ZeroInt(),
		LastBlockTime:   1_797_292_800,
	}
	require.NoError(t, e.Validate())
	require.True(t, capAmt.Equal(e.Released(e.EndTime)))
	half := e.Released((e.StartTime + e.EndTime) / 2)
	require.True(t, half.Equal(capAmt.QuoRaw(2)), "half %s", half)
}

// Random schedules and block times: the extra never exceeds any of the
// limits, and the cumulative total never runs ahead of the release limit.
func TestExtraEmission_RandomRuns(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	for run := 0; run < 300; run++ {
		start := int64(1 + rng.Intn(1_000_000))
		e := types.ExtraEmission{
			StartTime:       start,
			EndTime:         start + int64(1+rng.Intn(10_000)),
			Cap:             math.NewInt(rng.Int63n(1_000_000_000_000)),
			PerBlockCeiling: math.NewInt(rng.Int63n(1_000_000_000)),
			Minted:          math.ZeroInt(),
			LastBlockTime:   start,
		}
		require.NoError(t, e.Validate())

		ts := start - int64(rng.Intn(10))
		for ts < e.EndTime+10 {
			extra := e.NextAmount(ts)
			require.False(t, extra.IsNegative())
			require.True(t, extra.LTE(e.PerBlockCeiling))
			require.True(t, extra.LTE(e.Remaining()))
			if ts < e.StartTime || ts >= e.EndTime {
				require.True(t, extra.IsZero())
			}
			if ts > e.LastBlockTime {
				byTime := e.Cap.MulRaw(ts - e.LastBlockTime).QuoRaw(e.EndTime - e.StartTime)
				require.True(t, extra.LTE(byTime), "run %d t=%d extra over the elapsed-time rate", run, ts)
			} else {
				require.True(t, extra.IsZero())
			}

			e.Minted = e.Minted.Add(extra)
			if ts > e.LastBlockTime && ts < e.EndTime {
				e.LastBlockTime = ts
			}
			require.NoError(t, e.Validate())
			require.True(t, e.Minted.LTE(e.Released(ts)), "run %d t=%d", run, ts)

			ts += int64(rng.Intn(5)) // 0 = two blocks in the same second
		}
	}
}
