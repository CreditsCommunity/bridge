package config

import (
	"strings"
	"testing"
)

func TestValidateConsole(t *testing.T) {
	const file = "/var/lib/relayer/keys/console.token"
	set := func(listen, token string) func(*Config) {
		return func(c *Config) { c.Control.ConsoleListen, c.Control.ConsoleTokenFile = listen, token }
	}
	for _, ok := range []func(*Config){set("", ""), set("127.0.0.1:8547", file), set("[::1]:8547", file)} {
		c := base(t)
		ok(&c)
		if err := c.Validate(); err != nil {
			t.Fatal(c.Control, err)
		}
	}
	for want, muts := range map[string][]func(*Config){
		"console_listen": {set("0.0.0.0:8547", file), set(":8547", file), set("localhost:8547", file),
			set("10.0.0.1:8547", file), set("127.0.0.1", file), set("127.0.0.1:0", file), set("127.0.0.1:http", file),
			set("[::]:8547", file), set("[::1%lo]:8547", file)},
		"console_token_file": {set("127.0.0.1:8547", ""), set("127.0.0.1:8547", "console.token"),
			func(c *Config) {
				set("127.0.0.1:8547", c.Publish.Dir+"/console.token")(c)
			}},
	} {
		for _, mut := range muts {
			c := base(t)
			mut(&c)
			if err := c.Validate(); err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s %+v: %v", want, c.Control, err)
			}
		}
	}
}
