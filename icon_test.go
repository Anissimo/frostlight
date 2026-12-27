package main

import (
	"encoding/binary"
	"testing"
)

func TestIconIsComplete(t *testing.T) {
	data := ico(snowflake())
	if want := 22 + 40 + iconSize*iconSize*4 + iconSize*4; len(data) != want {
		t.Fatalf("размер %d, ожидалось %d", len(data), want)
	}
	if kind := binary.LittleEndian.Uint16(data[2:]); kind != 1 {
		t.Errorf("тип %d, ожидался значок", kind)
	}
}
