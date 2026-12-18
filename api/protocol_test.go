package api

import "testing"

func TestSubscriberOverflowAndShutdown(t *testing.T) {
	h := NewHub()
	slow := h.Subscribe()
	fast := h.Subscribe()
	for i := range cap(slow) + 1 {
		h.Send(NexusPacket{Payload: i})
		select {
		case packet := <-fast:
			if packet.Payload != i {
				t.Fatal(packet)
			}
		default:
			t.Fatal("lost message on draining subscriber")
		}
	}
	if len(slow) != cap(slow) {
		t.Fatal("unexpected buffer")
	}
	h.Unsubscribe(fast)
	h.Close()
	h.Close()
	h.Send(NexusPacket{})
	for _, ch := range []<-chan NexusPacket{fast, h.Subscribe()} {
		if _, ok := <-ch; ok {
			t.Fatal("subscriber left open")
		}
	}
}
