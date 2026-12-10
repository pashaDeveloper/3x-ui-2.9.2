package service

import (
	"strings"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v2/database/model"
	"github.com/mhsanaei/3x-ui/v2/xray"
)

func TestPanelClientReceiptShowsDepletedQuotaAndPersianDates(t *testing.T) {
	now := time.Date(2026, time.December, 8, 8, 0, 0, 0, time.UTC)
	expiry := now.Add(4 * 24 * time.Hour)
	created := expiry.Add(-30 * 24 * time.Hour)
	inbound := &model.Inbound{Remark: "wg0", Port: 51826, Enable: true}
	traffic := xray.ClientTraffic{
		Id: 133, Enable: true, Total: 30 << 30, Down: 30 << 30,
		ExpiryTime: expiry.UnixMilli(), LastOnline: now.UnixMilli(),
	}
	receipt := panelClientReceipt("A&B", inbound, traffic, created.UnixMilli(), 0, now)
	for _, line := range []string{
		"نام: A&amp;B",
		"شناسه کانفیگ: 133",
		"وضعیت: غیرفعال",
		"روز باقی‌مانده: 4",
		"4 روز باقی‌مانده",
		"انقضا: ۱۴۰۵/۹/۲۱",
		"حجم باقی‌مانده: 0 GB",
		"آخرین اتصال: ۱۴۰۵/۹/۱۷، ۱۱:۳۰:۰۰",
	} {
		if !strings.Contains(receipt, line) {
			t.Errorf("missing %q in receipt:\n%s", line, receipt)
		}
	}
}
