package proxypool

import (
	"errors"
	"testing"
)

func TestBoundedProof_NodeStateMachineExhaustive(t *testing.T) {
	validStates := map[string]bool{
		NodeNew:     true,
		NodeActive:  true,
		NodeStale:   true,
		NodeDead:    true,
		NodeRetired: true,
	}
	states := []string{NodeNew, NodeActive, NodeStale, NodeDead, NodeRetired}
	boolPtr := func(v bool) *bool { return &v }
	probes := []*bool{nil, boolPtr(false), boolPtr(true)}
	failures := []int{0, 1, 2, 3, 4}
	retireThresholds := []int{0, 1, 3}

	checked := 0
	for _, cur := range states {
		for _, sourceSeen := range []bool{false, true} {
			for _, probe := range probes {
				for _, failCount := range failures {
					for _, threshold := range retireThresholds {
						checked++
						in := EvaluateNodeStateInput{
							SourceSeen:              sourceSeen,
							ProbeOK:                 probe,
							ConsecutiveFailures:     failCount,
							RetireAfterFailedProbes: threshold,
						}
						next, err := EvaluateNodeState(cur, in)
						if err != nil {
							t.Fatalf("valid state %q errored on %+v: %v", cur, in, err)
						}
						if !validStates[next] {
							t.Fatalf("invalid target state %q from (%q, %+v)", next, cur, in)
						}
						if next != cur && !nodeTransitions[cur][next] {
							t.Fatalf("illegal transition %q -> %q on %+v", cur, next, in)
						}
						if (cur == NodeNew || cur == NodeActive) && next == NodeRetired {
							t.Fatalf("direct retirement from %q on %+v", cur, in)
						}
						if cur == NodeRetired && (probe == nil || !*probe) && next != NodeRetired {
							t.Fatalf("RETIRED left without ProbeOK=true: next=%q on %+v", next, in)
						}
					}
				}
			}
		}
	}
	t.Logf("BOUNDED EXHAUSTIVE PROOF PASSED: %d valid (state, inputs) combinations verified", checked)
}

func TestInvariant_EvaluateNodeStateRejectsUnknownState(t *testing.T) {
	for _, sourceSeen := range []bool{false, true} {
		for _, probe := range []*bool{nil, new(bool)} {
			next, err := EvaluateNodeState("UNKNOWN", EvaluateNodeStateInput{SourceSeen: sourceSeen, ProbeOK: probe})
			var illegal *IllegalTransitionError
			if err == nil || !errors.As(err, &illegal) {
				t.Fatalf("EvaluateNodeState(\"UNKNOWN\", sourceSeen=%v, probe=%v) = (%q, %v), want IllegalTransitionError",
					sourceSeen, probe, next, err)
			}
		}
	}
}
