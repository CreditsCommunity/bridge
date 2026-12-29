package scenarios

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// relayer-e2e asks for the suite without an environment first, to check its name: every suite the workflow runs has to
// be listed then, which is before it reads anything of the environment.
func TestEverySuiteOfTheWorkflowIsListedWithoutAnEnvironment(t *testing.T) {
	data, err := os.ReadFile("../../../.github/workflows/relayer.yml")
	if err != nil {
		t.Fatal(err)
	}
	// the options of the choices and the arrays of the network matrix; smoke and load have jobs of their own
	names := []string{"smoke", "load"}
	lists := regexp.MustCompile(`options: \[([^\]]*)\]|'\[("network[^\]]*)\]'`).FindAllStringSubmatch(string(data), -1)
	for _, m := range lists {
		for _, name := range strings.Split(m[1]+m[2], ",") {
			if name = strings.Trim(strings.TrimSpace(name), `'"`); name != "" {
				names = append(names, name)
			}
		}
	}
	for _, want := range []string{"release", "attacks-debits", "network-coalition", "network-smoke"} {
		if !slices.Contains(names, want) {
			t.Fatalf("the workflow's suites were not read: no %s in %v", want, names)
		}
	}
	for _, name := range names {
		func() {
			defer func() {
				if p := recover(); p != nil {
					t.Errorf("suite %s reads the environment while it is listed: %v", name, p)
				}
			}()
			if list, err := Suite(name, nil); err != nil || len(list) == 0 {
				t.Errorf("suite %s: %d scenarios, %v", name, len(list), err)
			}
		}()
	}
}
