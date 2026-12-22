package loops

// SetFoldBuckets sets the bucket roots of one of Custody's folds, so that a test does not need 262,144 records.
func (e *Env) SetFoldBuckets(n uint64) { e.foldBuckets = n }

// SetMaxScans lowers the limit of one history of Bonds, so that a test does not need a million rows.
func (e *Env) SetMaxScans(n int) { e.maxScans = n }
