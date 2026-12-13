package ir

import "testing"

func TestRecordTicketRoundTrip(t *testing.T) {
	for _, size := range []int{1, 255, 256, 257, 65536, 65537, 1 << 17, 1<<17 + 1, 1 << 24} {
		for _, off := range []int{0, size / 2, size - 1} {
			for _, pc := range []uint32{0, 1, 0x3fff, 0x4000, 0xffff, 0x123456, 0xffffff} {
				ticket, ok := MakeRecordTicket(pc, off, size)
				mask := (uint32(1) << ticket.PCBits) - 1
				if !ok || ticket.Prefix&mask != 0 || ticket.Prefix|ticket.Value&mask != pc || int(ticket.Value>>ticket.PCBits) != off {
					t.Fatalf("pc=%#x offset=%d size=%d got %+v", pc, off, size, ticket)
				}
			}
		}
	}
	if _, ok := MakeRecordTicket(1<<24, 0, 256); ok {
		t.Fatal("truncated PC")
	}
	for _, p := range [][2]int{{0, 0}, {-1, 256}, {256, 256}, {0, 1<<24 + 1}} {
		if _, ok := MakeRecordTicket(0, p[0], p[1]); ok {
			t.Fatalf("accepted %v", p)
		}
	}
}
