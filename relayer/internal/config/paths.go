package config

// NamedPath is a path of the configuration with the name of its setting.
type NamedPath struct{ Name, Path string }

// PrivatePaths are the paths that must never leave the machine nor be reached by code the relayer does not
// trust: keys, the node's data, the store, the TLS key, the control socket and the console token. A setting
// that is not filled in has an empty path. Every such list is this one.
func (c Config) PrivatePaths() []NamedPath {
	return []NamedPath{
		{"keys.dir", c.Keys.Dir},
		{"keys.node_data_dir", c.Keys.NodeDataDir},
		{"credits.node_key_file", c.Credits.NodeKeyFile},
		{"polygon.signer_key_file", c.Polygon.SignerKeyFile},
		{"polygon.submitter_key_file", c.Polygon.SubmitterKeyFile},
		{"store.path", c.Store.Path},
		{"publish.tls_key", c.Publish.TLSKey},
		{"control.socket", c.Control.Socket},
		{"control.console_token_file", c.Control.ConsoleTokenFile},
	}
}

// ServedPaths are the directories served over HTTP.
func (c Config) ServedPaths() []NamedPath {
	return []NamedPath{{"publish.dir", c.Publish.Dir}, {"publish.claim_page_dir", c.Publish.ClaimPageDir}}
}
