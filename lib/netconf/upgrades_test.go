package netconf_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/piplabs/story/lib/netconf"
)

func TestGetUpgradeHeight(t *testing.T) {
	tcs := []struct {
		name           string
		chainID        string
		upgradeName    string
		expectedErr    string
		expectedResult int64
	}{
		{
			name:        "unknown chain ID",
			chainID:     "unknown-chain-id",
			upgradeName: netconf.Terence,
			expectedErr: netconf.ErrUnknownChainID.Error(),
		},
		{
			name:        "unknown upgrade name",
			chainID:     netconf.TestChainID,
			upgradeName: "unknown-upgrade",
			expectedErr: netconf.ErrUnknownUpgrade.Error(),
		},
		{
			name:           "known chain ID and upgrade name",
			chainID:        netconf.TestChainID,
			upgradeName:    netconf.Terence,
			expectedResult: 50,
		},
	}

	for _, tc := range tcs {
		t.Run(tc.name, func(t *testing.T) {
			upgradeHeight, err := netconf.GetUpgradeHeight(tc.chainID, tc.upgradeName)

			if tc.expectedErr != "" {
				require.Error(t, err)
				require.ErrorContains(t, err, tc.expectedErr)
			} else {
				require.Equal(t, tc.expectedResult, upgradeHeight)
			}
		})
	}
}

func TestIsSeneca(t *testing.T) {
	// TestChainID has Seneca registered at height 300.
	tcs := []struct {
		name        string
		chainID     string
		blockNumber int64
		expected    bool
		expectErr   bool
	}{
		{
			name:        "before seneca",
			chainID:     netconf.TestChainID,
			blockNumber: 299,
			expected:    false,
		},
		{
			name:        "at seneca",
			chainID:     netconf.TestChainID,
			blockNumber: 300,
			expected:    true,
		},
		{
			name:        "after seneca",
			chainID:     netconf.TestChainID,
			blockNumber: 1_000_000,
			expected:    true,
		},
		{
			name:        "unknown chain id",
			chainID:     "unknown-chain-id",
			blockNumber: 1,
			expectErr:   true,
		},
	}

	for _, tc := range tcs {
		t.Run(tc.name, func(t *testing.T) {
			got, err := netconf.IsSeneca(tc.chainID, tc.blockNumber)
			if tc.expectErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.expected, got)
		})
	}
}

func TestIsFrontinus(t *testing.T) {
	tcs := []struct {
		name           string
		chainID        string
		blockNumber    int64
		expectedActive bool
		expectedErr    string
	}{
		// TestChainID has Frontinus = 500.
		{name: "TestChainID well before Frontinus", chainID: netconf.TestChainID, blockNumber: 100, expectedActive: false},
		{name: "TestChainID one block before Frontinus", chainID: netconf.TestChainID, blockNumber: 499, expectedActive: false},
		{name: "TestChainID at Frontinus height", chainID: netconf.TestChainID, blockNumber: 500, expectedActive: true},
		{name: "TestChainID after Frontinus", chainID: netconf.TestChainID, blockNumber: 1_000_000, expectedActive: true},

		// LocalChainID has Frontinus = 200.
		{name: "LocalChainID before Frontinus", chainID: netconf.LocalChainID, blockNumber: 100, expectedActive: false},
		{name: "LocalChainID at Frontinus", chainID: netconf.LocalChainID, blockNumber: 200, expectedActive: true},

		// StoryLocalnetID has Frontinus = 200.
		{name: "StoryLocalnetID at Frontinus", chainID: netconf.StoryLocalnetID, blockNumber: 200, expectedActive: true},

		// AeneidChainID has Frontinus = 28080000.
		{name: "AeneidChainID one block before Frontinus", chainID: netconf.AeneidChainID, blockNumber: 28_079_999, expectedActive: false},
		{name: "AeneidChainID at Frontinus", chainID: netconf.AeneidChainID, blockNumber: 28_080_000, expectedActive: true},

		// StoryChainID has Frontinus = 26488000.
		{name: "StoryChainID one block before Frontinus", chainID: netconf.StoryChainID, blockNumber: 26_487_999, expectedActive: false},
		{name: "StoryChainID at Frontinus", chainID: netconf.StoryChainID, blockNumber: 26_488_000, expectedActive: true},

		// Unknown chain ID returns ErrUnknownChainID.
		{name: "unknown chain ID", chainID: "fictitious-chain", blockNumber: 1, expectedActive: false, expectedErr: netconf.ErrUnknownChainID.Error()},
	}

	for _, tc := range tcs {
		t.Run(tc.name, func(t *testing.T) {
			active, err := netconf.IsFrontinus(tc.chainID, tc.blockNumber)
			require.Equal(t, tc.expectedActive, active, "active flag mismatch")
			if tc.expectedErr != "" {
				require.Error(t, err)
				require.ErrorContains(t, err, tc.expectedErr)
			} else {
				require.NoError(t, err)
			}
		})
	}
}
