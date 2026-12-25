package config

import (
	"reflect"
	"slices"
	"testing"
)

// Every setting that can hold text is one of these. A new one fails TestEveryTextSettingHasADecision until it
// is put in a class: a path that must never leave the machine also belongs in PrivatePaths, one that is served
// in ServedPaths.
var textSettings = map[string]string{
	"keys.dir": "private", "keys.node_data_dir": "private", "credits.node_key_file": "private",
	"polygon.signer_key_file": "private", "polygon.submitter_key_file": "private", "store.path": "private",
	"publish.tls_key": "private", "control.socket": "private", "control.console_token_file": "private",

	"publish.dir": "served", "publish.claim_page_dir": "served",

	"publish.tls_cert": "public file", "replay.executor_jar": "executor code", "replay.jdk": "executor code",

	"credits.node_api": "not a path", "credits.max_fee_cs": "not a path", "credits.min_balance_cs": "not a path",
	"contracts.registry": "not a path", "contracts.bonds": "not a path", "contracts.token": "not a path",
	"contracts.mint": "not a path", "contracts.custody": "not a path", "contracts.exchange": "not a path",
	"contracts.attest": "not a path", "contracts.tally": "not a path", "contracts.rewards": "not a path",
	"contracts.gov": "not a path", "polygon.vault": "not a path", "polygon.rpc": "not a path",
	"polygon.polygon_wallet": "not a path", "polygon.min_submitter_pol": "not a path",
	"polygon.queue_min_usdc": "not a path",
	"keys.node_user":         "not a path", "publish.listen": "not a path", "publish.public_url": "not a path",
	"control.console_listen": "not a path", "replay.classes": "not a path", "relayer.founders": "not a path",
}

func TestEveryTextSettingHasADecision(t *testing.T) {
	var c Config
	seen := map[string]bool{}
	v := reflect.ValueOf(&c).Elem()
	for i := range v.NumField() {
		section := v.Type().Field(i).Tag.Get("toml")
		st := v.Field(i)
		for j := range st.NumField() {
			name := section + "." + st.Type().Field(j).Tag.Get("toml")
			f := st.Field(j)
			switch {
			case f.Kind() == reflect.String:
				f.SetString("/x/" + name)
			case f.Kind() == reflect.Slice && f.Type().Elem().Kind() == reflect.String,
				f.Kind() == reflect.Map && f.Type().Elem().Kind() == reflect.String:
			case f.Kind() == reflect.Struct && f.Type() != reflect.TypeOf(Duration{}), f.Kind() == reflect.Pointer:
				t.Errorf("%s: a nested setting this test does not walk", name)
				continue
			default:
				continue
			}
			seen[name] = true
			if textSettings[name] == "" {
				t.Errorf("%s has no class: is it a path the relayer must keep private?", name)
			}
		}
	}
	for name := range textSettings {
		if !seen[name] {
			t.Errorf("%s is classed but is no setting", name)
		}
	}
	listed := func(l []NamedPath) (out []string) {
		for _, p := range l {
			if p.Path != "/x/"+p.Name {
				t.Errorf("%s is listed with the value of another setting: %s", p.Name, p.Path)
			}
			out = append(out, p.Name)
		}
		slices.Sort(out)
		return out
	}
	for class, got := range map[string][]string{"private": listed(c.PrivatePaths()), "served": listed(c.ServedPaths())} {
		var want []string
		for name, k := range textSettings {
			if k == class {
				want = append(want, name)
			}
		}
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("%s paths %v, want %v", class, got, want)
		}
	}
}
