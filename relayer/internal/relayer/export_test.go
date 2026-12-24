package relayer

// Background says whether the step of name runs in the background.
func (r *Relayer) Background(name string) bool {
	for _, t := range r.steps {
		if t.name == name {
			return t.background
		}
	}
	return false
}
