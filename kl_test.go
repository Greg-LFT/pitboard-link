package main

import (
	"testing"
	"time"
)

func TestScriptRefus(t *testing.T) {
	k := &Klipper{slot: 99}
	c, _ := klMacros.LoadOrStore(99, &klMacrosCache{})
	mc := c.(*klMacrosCache)
	mc.set = map[string]bool{"PURGE_LINE": true}
	mc.at = timeNowForTest()
	cas := []struct {
		s     string
		impr  bool
		refus bool
	}{
		{"M104 S200", true, false},
		{"G28", true, true},
		{"G28", false, false},
		{"G91\nG1 Z10 F600\nG90", false, false},
		{"G1 X10", true, true},
		{"PURGE_LINE", true, false},
		{"FORCE_MOVE STEPPER=stepper_x DISTANCE=10 VELOCITY=5", false, true},
		{"M112", false, true},
		{"BED_MESH_CALIBRATE", false, false},
		{"SAVE_CONFIG", true, true},
		{"; commentaire\nM140 S60", true, false},
	}
	for _, c := range cas {
		r := k.scriptRefus(c.s, c.impr)
		if (r != "") != c.refus {
			t.Errorf("%q (impression=%v) : refus=%q", c.s, c.impr, r)
		}
	}
}

func timeNowForTest() time.Time { return time.Now() }
