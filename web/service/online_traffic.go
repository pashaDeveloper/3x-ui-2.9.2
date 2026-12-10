package service

import (
	"sync/atomic"
	"time"

	"github.com/mhsanaei/3x-ui/v2/xray"
)

type OnlineClientTraffic struct {
	Up   int64 `json:"up"`
	Down int64 `json:"down"`
}

type OnlineTrafficSample struct {
	CollectedAt int64                          `json:"collectedAt"`
	Clients     map[string]OnlineClientTraffic `json:"clients"`
}

var onlineTrafficSample atomic.Pointer[OnlineTrafficSample]

// RecordOnlineTraffic publishes the upload and download deltas for one collection.
func (s *InboundService) RecordOnlineTraffic(deltas []*xray.ClientTraffic) OnlineTrafficSample {
	sample := OnlineTrafficSample{
		CollectedAt: time.Now().UnixMilli(),
		Clients:     make(map[string]OnlineClientTraffic),
	}
	if len(deltas) > 0 {
		online := make(map[string]bool)
		for _, email := range s.GetOnlineClients() {
			online[email] = true
		}
		for _, delta := range deltas {
			if online[delta.Email] && delta.Up+delta.Down > 0 {
				usage := sample.Clients[delta.Email]
				usage.Up += delta.Up
				usage.Down += delta.Down
				sample.Clients[delta.Email] = usage
			}
		}
	}
	onlineTrafficSample.Store(&sample)
	return sample
}

// GetOnlineTraffic returns a read-only snapshot of the latest collection.
func (s *InboundService) GetOnlineTraffic() OnlineTrafficSample {
	if sample := onlineTrafficSample.Load(); sample != nil {
		return *sample
	}
	return OnlineTrafficSample{}
}
