package main

import (
	"bytes"
	"fmt"
)

func runFunctional() {
	type payloadCase struct {
		name string
		data []byte
	}
	cases := []payloadCase{
		{name: "nil", data: nil},
		{name: "empty", data: []byte{}},
		{name: "ascii-command", data: []byte("READ EF.COM ")},
		{name: "binary-256", data: bytes.Repeat([]byte{0x5a}, 256)},
		{name: "unicode", data: []byte("证件读取✓🔐")},
		{name: "chain-boundary-256", data: bytes.Repeat([]byte("Q"), 256)},
		{name: "binary-zero-byte", data: append([]byte{0}, bytes.Repeat([]byte{0x01}, 63)...)},
	}

	verified := 0
	total := 0
	for _, mapping := range []string{"generic", "integrated"} {
		d := newChannel(4, 256, 256, 100)
		session, err := openSessionWithMapping(d, mapping)
		if err != nil {
			addScenario("functional/roundtrip-matrix", false, fmt.Sprintf("%s open failed: %v", mapping, err), nil)
			return
		}
		for _, tc := range cases {
			total++
			sealed, err := d.SealMessage(session.ID, tc.data)
			if err != nil {
				addScenario("functional/roundtrip-matrix", false, fmt.Sprintf("%s/%s seal failed: %v", mapping, tc.name, err), nil)
				return
			}
			opened, err := d.OpenMessage(session.ID, sealed)
			if err != nil {
				addScenario("functional/roundtrip-matrix", false, fmt.Sprintf("%s/%s open failed: %v", mapping, tc.name, err), nil)
				return
			}
			if !bytes.Equal(opened, tc.data) {
				addScenario("functional/roundtrip-matrix", false, fmt.Sprintf("%s/%s payload mismatch", mapping, tc.name), nil)
				return
			}
			verified++
		}
	}
	addScenario("functional/roundtrip-matrix", verified == total,
		fmt.Sprintf("verified %d/%d seal-open round trips (nil/empty/binary/unicode/boundary, both mappings)", verified, total),
		map[string]any{"verified": verified, "total": total})
}
