package loops

// SetFoldBuckets sets the bucket roots of one of Custody's folds, so that a test does not need 262,144 records.
func (e *Env) SetFoldBuckets(n uint64) { e.foldBuckets = n }
