package pipeline_test

import "math/rand"

func randInt63n(seed, n int64) int64 { return rand.New(rand.NewSource(seed)).Int63n(n) }
