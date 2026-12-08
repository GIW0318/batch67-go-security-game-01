package main

import (
	"math"
	"math/rand"
	"strings"

	impl "gsb/batch67-go-game-dev-14"
)

const (
	anglePi           = math.Pi
	mathPi            = math.Pi
	oracleAngleEpsDeg = 1e-9
)

func angleRad(degrees float64) float64 { return degrees * math.Pi / 180 }
func cosDeg(degrees float64) float64   { return math.Cos(angleRad(degrees)) }
func sinDeg(degrees float64) float64   { return math.Sin(angleRad(degrees)) }
func cosFloat(radians float64) float64 { return math.Cos(radians) }
func sinFloat(radians float64) float64 { return math.Sin(radians) }

func shuffleHits(hits []impl.HitRequest) {
	rng := rand.New(rand.NewSource(20261209))
	rng.Shuffle(len(hits), func(i, k int) { hits[i], hits[k] = hits[k], hits[i] })
}

func stringContains(s, substr string) bool { return strings.Contains(s, substr) }

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}
