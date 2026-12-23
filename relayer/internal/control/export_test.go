package control

// Kinds are the operations a plan can be made of.
func Kinds() []string {
	var out []string
	for k := range NewService(nil, Options{}).builders() {
		out = append(out, k)
	}
	return out
}
