package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/mhsanaei/3x-ui/v2/config"
	"github.com/mhsanaei/3x-ui/v2/database"
	"github.com/mhsanaei/3x-ui/v2/database/model"
)

var centralBot = struct {
	sync.Mutex
	lastSeen time.Time
}{}

var centralBotCode = regexp.MustCompile(`^[A-Za-z0-9_-]{32}$`)
var centralBotPanelID = regexp.MustCompile(`^[a-f0-9]{8}$`)
var centralBotOwnerID = regexp.MustCompile(`^[1-9][0-9]{0,15}$`)
var centralBotJobID = regexp.MustCompile(`^[a-f0-9]{24}$`)

var centralBotHTTP = &http.Client{
	Timeout: 8 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

type centralBotConnection struct {
	URL   string
	Key   string
	Code  string `json:",omitempty"`
	Admin int
	Name  string
	ID    string
	Owner string
}

type CentralBotStatus struct {
	Paired bool   `json:"paired"`
	Online bool   `json:"online"`
	Name   string `json:"name"`
	HubURL string `json:"hubUrl"`
	Owner  string `json:"owner"`
}

func centralBotPath() string {
	return filepath.Join(config.GetDBFolderPath(), "central-bot.json")
}

func readCentralBot() (centralBotConnection, error) {
	var connection centralBotConnection
	data, err := os.ReadFile(centralBotPath())
	if errors.Is(err, os.ErrNotExist) {
		return connection, nil
	}
	if err != nil {
		return connection, err
	}
	err = json.Unmarshal(data, &connection)
	return connection, err
}

func writeCentralBot(connection centralBotConnection) error {
	file, err := os.CreateTemp(config.GetDBFolderPath(), ".central-bot-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	err = json.NewEncoder(file).Encode(connection)
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(file.Name(), centralBotPath())
}

func GetCentralBotStatus() (CentralBotStatus, error) {
	centralBot.Lock()
	defer centralBot.Unlock()
	connection, err := readCentralBot()
	return CentralBotStatus{
		Paired: connection.ID != "",
		Online: connection.ID != "" && time.Since(centralBot.lastSeen) < 30*time.Second,
		Name:   connection.Name, HubURL: connection.URL, Owner: connection.Owner,
	}, err
}

func parseCentralBotCode(fullCode string) (string, string, error) {
	fullCode = strings.TrimSpace(fullCode)
	if len(fullCode) <= 2048 && strings.HasPrefix(fullCode, "cb1_") {
		decoded, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(fullCode, "cb1_"))
		if err == nil {
			fullCode = string(decoded)
		}
	}
	address, err := url.Parse(fullCode)
	if len(fullCode) > 2048 || err != nil || address.Scheme != "https" ||
		address.Hostname() == "" || address.User != nil ||
		(address.EscapedPath() != "/" && address.EscapedPath() != "") ||
		address.ForceQuery || address.RawQuery != "" ||
		!centralBotCode.MatchString(address.EscapedFragment()) {
		return "", "", errors.New("کد کامل HTTPS صادرشده توسط ربات را وارد کنید")
	}
	return "https://" + address.Host, address.Fragment, nil
}

func (connection centralBotConnection) request(ctx context.Context, endpoint string, body, result any) (int, error) {
	var payload bytes.Buffer
	if err := json.NewEncoder(&payload).Encode(body); err != nil {
		return 0, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, connection.URL+"/v1/"+endpoint, &payload)
	if err != nil {
		return 0, errors.New("آدرس ربات مرکزی معتبر نیست")
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+connection.Key)
	response, err := centralBotHTTP.Do(request)
	if err != nil {
		return 0, errors.New("ارتباط HTTPS با ربات مرکزی برقرار نشد")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return response.StatusCode, fmt.Errorf("ربات مرکزی درخواست را نپذیرفت (%d)", response.StatusCode)
	}
	if result != nil {
		err = json.NewDecoder(io.LimitReader(response.Body, 64<<10)).Decode(result)
	}
	return response.StatusCode, err
}

func PairCentralBot(ctx context.Context, admin int, fullCode, name string) error {
	hubURL, code, err := parseCentralBotCode(fullCode)
	if err != nil {
		return err
	}
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 80 {
		return errors.New("نام سرور باید بین ۱ تا ۸۰ نویسه باشد")
	}
	centralBot.Lock()
	defer centralBot.Unlock()
	connection, err := readCentralBot()
	if err != nil {
		return err
	}
	if connection.ID != "" {
		return errors.New("ابتدا اتصال فعلی را قطع کنید")
	}
	if connection.URL != hubURL || connection.Code != code || connection.Admin != admin {
		key := make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return err
		}
		connection = centralBotConnection{URL: hubURL, Code: code, Key: hex.EncodeToString(key), Admin: admin, Name: name}
		if err := writeCentralBot(connection); err != nil {
			return err
		}
	}
	keyHash := sha256.Sum256([]byte(connection.Key))
	var result struct {
		PanelID  string
		Owner    string
		Protocol int
		Type     string
	}
	status, err := connection.request(ctx, "pair/3x-ui", map[string]string{
		"code": code, "keyHash": hex.EncodeToString(keyHash[:]), "name": connection.Name,
	}, &result)
	if status == http.StatusNotFound || status == http.StatusUnauthorized {
		return errors.New("نسخهٔ ربات مرکزی از اتصال 3x-ui پشتیبانی نمی‌کند")
	}
	if err != nil {
		return err
	}
	if result.Protocol != 1 || result.Type != "3x-ui" ||
		!centralBotPanelID.MatchString(result.PanelID) || !centralBotOwnerID.MatchString(result.Owner) {
		return errors.New("نسخهٔ ربات مرکزی از اتصال 3x-ui پشتیبانی نمی‌کند")
	}
	connection.ID, connection.Owner, connection.Code = result.PanelID, result.Owner, ""
	return writeCentralBot(connection)
}

func DisconnectCentralBot(ctx context.Context) error {
	centralBot.Lock()
	defer centralBot.Unlock()
	connection, err := readCentralBot()
	if err != nil {
		return err
	}
	if connection.Key != "" {
		status, err := connection.request(ctx, "disconnect", struct{}{}, nil)
		if err != nil && status != http.StatusUnauthorized {
			return err
		}
	}
	centralBot.lastSeen = time.Time{}
	err = os.Remove(centralBotPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

type centralBotJob struct {
	ID, ChatID, OwnerID, Text, Callback string
}

type centralBotButton struct {
	Text   string `json:"text"`
	Action string `json:"callback_data"`
}

type centralBotResult struct {
	ID    string `json:"id"`
	Reply struct {
		Text     string               `json:"text"`
		Keyboard [][]centralBotButton `json:"keyboard"`
	} `json:"reply"`
}

func centralBotReply(admin model.User, job centralBotJob) string {
	action := strings.TrimSpace(job.Text)
	if job.Callback != "" {
		action = job.Callback
	}
	switch action {
	case "menu", "/start", "/menu", "/help":
		return "مدیریت 3x-ui\n\n/add_client <inbound_id> <email>\n/clients <inbound_id> [page]\n/debtors [page]\n/status <email>\n/enable <email>\n/disable <email>"
	case "/stats":
		if !admin.IsSuperuser {
			return adminBotCommand(admin, action)
		}
		stats, err := collectBotStats()
		if err != nil {
			return "دریافت آمار ممکن نشد."
		}
		return stats.total.format("آمار پنل")
	default:
		reply := adminBotCommand(admin, action)
		if reply != "" {
			return reply
		}
		return "دستور را از منوی سرور انتخاب کنید."
	}
}

func RunCentralBot(ctx context.Context) {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	var pending *centralBotResult
	var pendingKey string
	sendResult := func(connection centralBotConnection) {
		if _, err := connection.request(ctx, "result", pending, nil); err == nil {
			pending = nil
		}
	}
	tick := func() {
		centralBot.Lock()
		defer centralBot.Unlock()
		connection, err := readCentralBot()
		if err != nil || connection.ID == "" || ctx.Err() != nil {
			return
		}
		var admin model.User
		if database.GetDB().First(&admin, connection.Admin).Error != nil || !admin.IsSuperuser {
			return
		}
		if pending != nil && pendingKey != connection.Key {
			pending = nil
		}
		if pending != nil {
			sendResult(connection)
			return
		}
		var result struct {
			Protocol int
			Job      *centralBotJob
		}
		if _, err := connection.request(ctx, "poll", struct{}{}, &result); err != nil || result.Protocol != 1 {
			return
		}
		centralBot.lastSeen = time.Now()
		job := result.Job
		if job == nil || !centralBotJobID.MatchString(job.ID) {
			return
		}
		owner := job.OwnerID
		if owner == "" {
			owner = job.ChatID
		}
		text := "دسترسی این حساب به پنل تأیید نشد."
		if owner == connection.Owner && centralBotOwnerID.MatchString(job.ChatID) {
			text = centralBotReply(admin, *job)
		}
		pendingKey = connection.Key
		pending = &centralBotResult{ID: job.ID}
		pending.Reply.Text = text
		pending.Reply.Keyboard = [][]centralBotButton{
			{{"اینباندها", "/inbounds"}, {"وضعیت سرور", "/system"}},
			{{"آمار", "/stats"}, {"کاربران آنلاین", "/online"}},
			{{"منوی سرور", "menu"}},
		}
		sendResult(connection)
	}
	for ctx.Err() == nil {
		tick()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
