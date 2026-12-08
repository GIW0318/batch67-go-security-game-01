package main

import "math/rand"

func randNew(seed int64) *rand.Rand { return rand.New(rand.NewSource(seed)) }

func rngInt(r *rand.Rand, n int) int { return r.Intn(n) }
