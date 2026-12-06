package controller

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

const panelUpdateRepo = "pashaDeveloper/3x-ui-2.9.2"
const panelUpdateUnit = "x-ui-panel-update"

// The source installer stamps the exact commit used to build the running panel.
var installedSourceRevision string
var panelRevisionPattern = regexp.MustCompile("^[0-9a-f]{40}$")

type panelUpdateCheck struct {
	mu        sync.Mutex
	nextCheck time.Time
	revision  string
}

func (u *panelUpdateCheck) latest() string {
	u.mu.Lock()
	defer u.mu.Unlock()
	if time.Now().Before(u.nextCheck) {
		return u.revision
	}
	u.nextCheck = time.Now().Add(time.Minute)
	u.revision = ""

	client := http.Client{Timeout: 5 * time.Second}
	apiURL := "https://api.github.com/repos/" + panelUpdateRepo
	var head struct {
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	if !readPanelUpdateJSON(&client, apiURL+"/git/ref/heads/main", &head) ||
		!panelRevisionPattern.MatchString(head.Object.SHA) || head.Object.SHA == installedSourceRevision {
		return ""
	}

	var comparison struct {
		Status    string `json:"status"`
		MergeBase struct {
			SHA string `json:"sha"`
		} `json:"merge_base_commit"`
	}
	if !readPanelUpdateJSON(&client, apiURL+"/compare/"+installedSourceRevision+"..."+head.Object.SHA+"?per_page=1", &comparison) ||
		comparison.Status != "ahead" || comparison.MergeBase.SHA != installedSourceRevision {
		return ""
	}

	u.revision = head.Object.SHA
	return u.revision
}

func readPanelUpdateJSON(client *http.Client, url string, target any) bool {
	response, err := client.Get(url)
	if err != nil {
		return false
	}
	defer response.Body.Close()
	return response.StatusCode == http.StatusOK &&
		json.NewDecoder(io.LimitReader(response.Body, 4<<20)).Decode(target) == nil
}

func (a *ServerController) getPanelUpdate(c *gin.Context) {
	if !canUpdatePanel() {
		jsonObj(c, nil, nil)
		return
	}
	state := panelUpdateState(c.Request.Context())
	status := gin.H{
		"installedRevision": installedSourceRevision,
		"state":             state,
	}
	if state == "running" {
		if phase, err := os.ReadFile("/run/" + panelUpdateUnit + "/phase"); err == nil {
			status["phase"] = strings.TrimSpace(string(phase))
		}
	} else if revision := a.panelUpdate.latest(); revision != "" {
		status["revision"] = revision
		status["compareUrl"] = "https://github.com/" + panelUpdateRepo + "/compare/" + installedSourceRevision + "..." + revision
	}
	jsonObj(c, status, nil)
}

func panelUpdateState(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	// is-active prints the state even when the update unit is inactive or failed.
	output, _ := exec.CommandContext(ctx, "systemctl", "is-active", panelUpdateUnit).Output()
	switch string(output) {
	case "activating\n", "active\n", "deactivating\n":
		return "running"
	case "failed\n":
		return "failed"
	default:
		return ""
	}
}

func canUpdatePanel() bool {
	if runtime.GOOS != "linux" || os.Geteuid() != 0 || !panelRevisionPattern.MatchString(installedSourceRevision) {
		return false
	}
	executable, err := os.Executable()
	if err != nil || executable != "/usr/local/x-ui/x-ui" {
		return false
	}
	_, err = os.Stat("/run/systemd/system")
	return err == nil
}

func (a *ServerController) startPanelUpdate(c *gin.Context) {
	if !isAjax(c) {
		c.Status(http.StatusForbidden)
		return
	}
	var request struct {
		Revision string `json:"revision"`
	}
	if !canUpdatePanel() || c.ShouldBindJSON(&request) != nil ||
		!panelRevisionPattern.MatchString(request.Revision) || request.Revision != a.panelUpdate.latest() {
		jsonObj(c, nil, errors.New("panel update is no longer available"))
		return
	}

	// Run independently of x-ui so the installer can stop and restart the panel.
	// The fixed unit name prevents concurrent installations.
	const install = `set -e
export XUI_UPDATE_PHASE_FILE="$RUNTIME_DIRECTORY/phase"
printf '%s\n' download > "$XUI_UPDATE_PHASE_FILE"
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
curl -fsSL --max-time 180 "https://codeload.github.com/pashaDeveloper/3x-ui-2.9.2/tar.gz/$1" -o "$work/source.tar.gz"
tar -xzf "$work/source.tar.gz" --strip-components=1 -C "$work"
rm -- "$work/source.tar.gz"
XUI_SOURCE_REVISION="$1" bash "$work/install.sh" --source --upgrade`
	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()
	if panelUpdateState(ctx) == "failed" {
		if err := exec.CommandContext(ctx, "systemctl", "reset-failed", panelUpdateUnit).Run(); err != nil {
			jsonObj(c, nil, errors.New("could not reset the failed panel update"))
			return
		}
	}
	err := exec.CommandContext(ctx, "systemd-run", "--unit="+panelUpdateUnit, "--property=Type=exec",
		"--property=RuntimeDirectory="+panelUpdateUnit,
		"--property=RuntimeMaxSec=45min", "--", "/bin/bash", "-c", install, "panel-update", request.Revision).Run()
	if err != nil {
		jsonObj(c, nil, errors.New("could not start the panel update; check x-ui-panel-update in the system journal"))
		return
	}
	jsonObj(c, nil, nil)
}
