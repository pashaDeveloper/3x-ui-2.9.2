package job

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v2/database/model"
	"github.com/mhsanaei/3x-ui/v2/web/service"
)

func TestInboundOnlineMonitor(t *testing.T) {
	clients := make([]model.Client, 11)
	clients[0].Email = "online-user"
	settings, err := json.Marshal(map[string][]model.Client{"clients": clients})
	if err != nil {
		t.Fatal(err)
	}
	smallSettings, err := json.Marshal(map[string][]model.Client{"clients": clients[:10]})
	if err != nil {
		t.Fatal(err)
	}
	inbounds := []*model.Inbound{
		{Id: 1, Enable: true, Settings: string(settings)},
		{Id: 2, Enable: true, Settings: string(smallSettings)},
		{Id: 3, Enable: false, Settings: string(settings)},
	}
	monitor := inboundOnlineMonitor{}
	start := time.Unix(1000, 0)
	for _, step := range []struct {
		after  time.Duration
		online bool
		alert  bool
	}{
		{0, true, false},
		{10 * time.Second, false, false},
		{70 * time.Second, false, false},
		{80 * time.Second, false, true},
		{90 * time.Second, false, false},
		{100 * time.Second, true, false},
		{110 * time.Second, false, false},
		{180 * time.Second, false, true},
	} {
		alerts := monitor.observe(start.Add(step.after), inbounds, map[string]bool{"online-user": step.online}, &service.InboundService{})
		want := 0
		if step.alert {
			want = 1
		}
		if len(alerts) != want {
			t.Fatalf("after %v: got %d alerts, want %d", step.after, len(alerts), want)
		}
		_, tracksEligibleInbound := monitor.periods[1]
		if (!step.online && (len(monitor.periods) != 1 || !tracksEligibleInbound)) ||
			(step.online && len(monitor.periods) != 0) {
			t.Fatalf("after %v: unexpectedly tracking %v", step.after, monitor.periods)
		}
	}
}
