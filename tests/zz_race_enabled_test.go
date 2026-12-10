//go:build race

package task

func init() {
	zzRaceEnabled = true
}
