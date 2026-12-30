// Package scenarios are the suites of the end-to-end tests (plan Task 38).
package scenarios

import (
	"context"
	"fmt"
	"runtime/debug"
	"strings"

	"github.com/CreditsCommunity/bridge/relayer/e2e/harness"
)

// Scenario is one check of a suite; its text says what it saw.
type Scenario struct {
	Name string
	Run  func(context.Context) (string, error)
}

// Result is the outcome of a scenario.
type Result struct {
	Name   string `json:"name"`
	Passed bool   `json:"passed"`
	// Skipped: the scenario was not run, or says that what it defends did not happen; it has not passed.
	Skipped bool   `json:"skipped"`
	Details string `json:"details"`
}

// notExercised begins the text of a scenario that ran and had nothing to check.
const notExercised = "not exercised"

// Report is what relayer-e2e writes.
type Report struct {
	Suite     string   `json:"suite"`
	Passed    bool     `json:"passed"`
	Scenarios []Result `json:"scenarios"`
	// Facts is what the suite measured (network).
	Facts map[string]any `json:"facts,omitempty"`
}

// Suite is the scenarios of a suite over env.
func Suite(name string, env *harness.Env) ([]Scenario, error) {
	switch name {
	case "smoke":
		return smoke(env), nil
	case "flows":
		return flows(env), nil
	case "votes":
		return votesFlows(env), nil
	case "epoch":
		return epochFlows(env), nil
	case "release":
		return releaseFlows(env), nil
	case "faults":
		return faultsSuite(env), nil
	case "faults-chain":
		// its digest divergence raises the one RelayerFlag of the suites
		return append(chainFaultsSuite(env), Scenario{"certificate-types",
			func(ctx context.Context) (string, error) { return types(ctx, env, "faults-chain") }}), nil
	case "recovery":
		return recoverySuite(env), nil
	case "operator":
		return operatorSuite(env), nil
	case "load":
		return load(env), nil
	case "attacks":
		return maliciousMinority(env), nil
	case "attacks-coalition":
		return coalitionClaims(env), nil
	case "attacks-burn":
		return coalitionBurn(env), nil
	case "attacks-credit":
		return coalitionCredit(env), nil
	case "attacks-debits":
		return coalitionDebits(env), nil
	case "stress-load", "network-stress":
		return stressLoad(env), nil
	case "stress-attack":
		return stressAttack(env), nil
	case "stress-soak":
		return stressSoak(env), nil
	case "stress-outage":
		return stressOutage(env), nil
	case "network":
		return networkSuite(env), nil
	case "network-live":
		return networkLive(env), nil
	case "network-faults":
		return networkFaults(env), nil
	case "network-false-claim":
		return networkFalseClaim(env), nil
	case "network-coalition":
		return networkCoalition(env), nil
	case "network-smoke":
		return networkSmoke(env), nil
	}
	return nil, fmt.Errorf("suite %q has no scenarios yet: only smoke, flows, votes, epoch, release, operator, faults, faults-chain, recovery, load, attacks*, stress-* and network*", name)
}

// Run runs the scenarios in order; those after a failed one are not run, since they would stand on a state that is not
// there. A report passes when it has scenarios and all passed.
func Run(ctx context.Context, suite string, list []Scenario) Report {
	r := Report{Suite: suite, Passed: len(list) > 0}
	for _, s := range list {
		res := Result{Name: s.Name, Skipped: true, Details: "not run"}
		if r.Passed {
			details, err := one(ctx, s)
			res.Skipped = err == nil && strings.HasPrefix(details, notExercised)
			res.Passed, res.Details = err == nil && !res.Skipped, details
			if err != nil {
				res.Details = err.Error()
			}
		}
		r.Passed = r.Passed && (res.Passed || res.Skipped)
		r.Scenarios = append(r.Scenarios, res)
	}
	return r
}

func one(ctx context.Context, s Scenario) (details string, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panic: %v\n%s", p, debug.Stack())
		}
	}()
	return s.Run(ctx)
}
