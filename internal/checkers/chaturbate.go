package checkers

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/bcmk/siren/v7/lib/cmdlib"
)

// ChaturbateCheckerConfig is the per-site config for Chaturbate.
type ChaturbateCheckerConfig struct {
	BaseCheckerConfig   `mapstructure:",squash"`
	UsersOnlineEndpoint string          `mapstructure:"users_online_endpoint"`
	Headers             [][2]string     `mapstructure:"headers"`
	Proxies             []cmdlib.Secret `mapstructure:"proxies"`
}

func (c *ChaturbateCheckerConfig) validate() error {
	if err := c.validateBase(); err != nil {
		return err
	}
	if c.UsersOnlineEndpoint == "" {
		return errors.New("configure users_online_endpoint")
	}
	if len(c.Proxies) == 0 {
		return errors.New("configure proxies")
	}
	for i, p := range c.Proxies {
		if p == "" {
			return fmt.Errorf("proxies[%d] is empty", i)
		}
		if _, err := url.Parse(string(p)); err != nil {
			return fmt.Errorf("proxies[%d]: invalid URL, %v", i, err)
		}
	}
	return nil
}

// ChaturbateChecker implements a checker for Chaturbate
type ChaturbateChecker struct {
	BaseChecker[*ChaturbateCheckerConfig]
	proxyClients []*http.Client
	nextProxy    atomic.Uint64
}

var _ Checker = &ChaturbateChecker{}

// Site returns the site name.
func (*ChaturbateChecker) Site() string { return "chaturbate" }

// Init loads chaturbate-checker.json.
func (c *ChaturbateChecker) Init(checkerCfgPath string) error {
	if err := c.ensureUninitialised(); err != nil {
		return err
	}
	cfg := &ChaturbateCheckerConfig{}
	if err := readCheckerConfig(cfg, c.Site(), checkerCfgPath); err != nil {
		return err
	}
	c.BaseChecker = NewBaseChecker(cfg)
	for i, p := range cfg.Proxies {
		u, err := url.Parse(string(p))
		if err != nil {
			return fmt.Errorf("proxies[%d]: invalid URL, %v", i, err)
		}
		c.proxyClients = append(c.proxyClients, cmdlib.HTTPClientWithProxy(cfg.Timeout(), u))
	}
	return nil
}

var chaturbateModelRegexp = regexp.MustCompile(`^(?:https?://)?(?:[A-Za-z]+\.)?chaturbate\.com(?:/p|/b)?/([A-Za-z0-9\-_@]+)/?(?:\?.*)?$`)

// NicknamePreprocessing preprocesses nickname to canonical form
func (c *ChaturbateChecker) NicknamePreprocessing(name string) string {
	m := chaturbateModelRegexp.FindStringSubmatch(name)
	if len(m) == 2 {
		name = m[1]
	}
	return strings.ToLower(name)
}

type chaturbateModel struct {
	Username    string `json:"username"`
	ImageURL    string `json:"image_url"`
	CurrentShow string `json:"current_show"`
	NumUsers    int    `json:"num_users"`
	RoomSubject string `json:"room_subject"`
}

type chaturbateResponse struct {
	RoomStatus    string `json:"room_status"`
	Status        *int   `json:"status"`
	Code          string `json:"code"`
	LastBroadcast string `json:"last_broadcast"`
}

func (c *ChaturbateChecker) pickProxyClient() *http.Client {
	idx := c.nextProxy.Add(1) - 1
	return c.proxyClients[idx%uint64(len(c.proxyClients))]
}

// QueryReliableStatuses queries each model's status
func (c *ChaturbateChecker) QueryReliableStatuses(
	nicknames []string,
	extras Extras,
) (map[string]cmdlib.StreamerInfoWithStatus, error) {
	return queryStreamersOneByOne(nicknames, extras, c.Cfg.MinRequestInterval(), c.queryStreamer)
}

// queryStreamer checks Chaturbate model status
func (c *ChaturbateChecker) queryStreamer(modelID string, extras Extras) (cmdlib.StreamerInfoWithStatus, error) {
	client := c.pickProxyClient()
	req, err := http.NewRequest("GET", fmt.Sprintf("https://chaturbate.com/api/biocontext/%s/?", modelID), nil)
	cmdlib.CheckErr(err)
	for _, h := range c.Cfg.Headers {
		req.Header.Set(h[0], h[1])
	}
	resp, err := client.Do(req)
	if err != nil {
		cmdlib.Lerr("cannot send a query, %v", err)
		return cmdlib.StreamerInfoWithStatus{Status: cmdlib.StatusUnknown}, nil
	}
	defer cmdlib.CloseBody(resp.Body)
	cmdlib.Ldbg("query status for %s: %d", req.URL, resp.StatusCode)
	if resp.StatusCode == 404 {
		return cmdlib.StreamerInfoWithStatus{Status: cmdlib.StatusNotFound}, nil
	}
	buf := bytes.Buffer{}
	if _, err := buf.ReadFrom(resp.Body); err != nil {
		cmdlib.Lerr("cannot read response for model %s, %v", modelID, err)
		return cmdlib.StreamerInfoWithStatus{Status: cmdlib.StatusUnknown}, nil
	}
	parsed := &chaturbateResponse{}
	if err := json.Unmarshal(buf.Bytes(), parsed); err != nil {
		cmdlib.Lerr("cannot parse response for model %s, %v", modelID, err)
		cmdlib.Ldbg("response: %s", buf.String())
		return cmdlib.StreamerInfoWithStatus{Status: cmdlib.StatusUnknown}, nil
	}
	if parsed.Status != nil {
		return cmdlib.StreamerInfoWithStatus{Status: chaturbateStatus(parsed.Code)}, nil
	}
	info := chaturbateRoomInfo(modelID, parsed)
	if extras&ExtraTimes != 0 {
		end, err := chaturbateWentOfflineAt(parsed)
		if err != nil {
			return info, err
		}
		info.WentOfflineAt = end
	}
	return info, nil
}

func chaturbateStatus(status string) cmdlib.StatusKind {
	switch status {
	case "access-denied":
		return cmdlib.StatusDenied
	case "unauthorized":
		return cmdlib.StatusDenied
	case "password-required":
		return cmdlib.StatusOnline | cmdlib.StatusOffline
	}
	return cmdlib.StatusUnknown
}

// chaturbateRoomInfo is what a room's biocontext tells of it.
// An online room gets the image Chaturbate's online list names after the nickname.
func chaturbateRoomInfo(modelID string, parsed *chaturbateResponse) cmdlib.StreamerInfoWithStatus {
	info := cmdlib.StreamerInfoWithStatus{
		StreamerInfo: cmdlib.StreamerInfo{ShowKind: chaturbateShowKind(parsed.RoomStatus)},
		Status:       chaturbateRoomStatus(parsed.RoomStatus),
	}
	if info.Status == cmdlib.StatusOnline {
		info.ImageURL = "https://thumb.live.mmcdn.com/ri/" + modelID + ".jpg"
	}
	return info
}

func chaturbateRoomStatus(roomStatus string) cmdlib.StatusKind {
	switch roomStatus {
	case "public":
		return cmdlib.StatusOnline
	case "private":
		return cmdlib.StatusOnline
	case "group":
		return cmdlib.StatusOnline
	case "hidden":
		return cmdlib.StatusOnline
	case "connecting":
		return cmdlib.StatusOnline
	case "password protected":
		return cmdlib.StatusOnline
	case "away":
		return cmdlib.StatusOffline
	case "offline":
		return cmdlib.StatusOffline
	}
	cmdlib.Lerr("cannot parse room status \"%s\"", roomStatus)
	return cmdlib.StatusUnknown
}

func chaturbateShowKind(currentShow string) cmdlib.ShowKind {
	switch currentShow {
	case "public":
		return cmdlib.ShowPublic
	case "hidden":
		return cmdlib.ShowHidden
	case "private":
		return cmdlib.ShowPrivate
	case "group":
		return cmdlib.ShowGroup
	case "away":
		return cmdlib.ShowAway
	}
	return cmdlib.ShowUnknown
}

// chaturbateTimeZone is the zone of last_broadcast, which stays UTC-7 all year
var chaturbateTimeZone = time.FixedZone("UTC-7", -7*60*60)

// chaturbateWentOfflineAt reads when an offline room's last broadcast ended
func chaturbateWentOfflineAt(parsed *chaturbateResponse) (*time.Time, error) {
	// A live or away room's last_broadcast can belong to an earlier broadcast
	if parsed.RoomStatus != "offline" || parsed.LastBroadcast == "" {
		return nil, nil
	}
	end, err := time.ParseInLocation("2006-01-02T15:04:05", parsed.LastBroadcast, chaturbateTimeZone)
	if err != nil {
		return nil, fmt.Errorf(
			"cannot parse the last broadcast's end: last_broadcast = %q, %v",
			parsed.LastBroadcast,
			err)
	}
	return &end, nil
}

// QueryOnlineStreamers returns Chaturbate online models
func (c *ChaturbateChecker) QueryOnlineStreamers() (map[string]cmdlib.StreamerInfo, error) {
	streamers := map[string]cmdlib.StreamerInfo{}
	resp, buf, err := cmdlib.OnlineQuery(c.Cfg.UsersOnlineEndpoint, c.Client, c.Cfg.Headers)
	if err != nil {
		return nil, fmt.Errorf("cannot send a query, %v", err)
	}
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("query status, %d", resp.StatusCode)
	}
	var parsed []chaturbateModel
	err = json.Unmarshal(buf.Bytes(), &parsed)
	if err != nil {
		cmdlib.Ldbg("response: %s", buf.String())
		return nil, fmt.Errorf("cannot parse response, %v", err)
	}
	for _, m := range parsed {
		modelID := strings.ToLower(m.Username)
		viewers := m.NumUsers
		streamers[modelID] = cmdlib.StreamerInfo{
			ImageURL: m.ImageURL,
			Viewers:  &viewers,
			ShowKind: chaturbateShowKind(m.CurrentShow),
			Subject:  m.RoomSubject,
		}
	}
	if len(streamers) == 0 {
		return nil, errors.New("zero online models reported")
	}
	return streamers, nil
}

// QueryFixedListOnlineStreamers is not implemented for online list checkers
func (c *ChaturbateChecker) QueryFixedListOnlineStreamers([]string, cmdlib.CheckMode) (map[string]cmdlib.StreamerInfo, error) {
	return nil, ErrNotImplemented
}

// Capabilities lists the surfaces Chaturbate exposes for dispatch.
func (*ChaturbateChecker) Capabilities() Capabilities {
	return Capabilities{
		SupportsQueryOnlineStreamers:          true,
		SupportsQueryFixedListOnlineStreamers: false,
		SupportsQueryFixedListStatuses:        false,
		SupportsQueryReliableStatuses:         true,
		SupportsExtraTimes:                    true,
		SupportsCLI:                           true,
		SupportsSubject:                       true,
		SupportsCustomAffiliateLink:           true,
	}
}

const chaturbateAffiliateHost = "chaturbate.com"

func isChaturbateAffiliateHost(host string) bool {
	host = strings.ToLower(host)
	return host == chaturbateAffiliateHost || strings.HasSuffix(host, "."+chaturbateAffiliateHost)
}

// campaign is the affiliate id, tour picks the payout program.
var chaturbateAffiliateParams = []string{"campaign", "tour", "track"}

var chaturbateAffiliateParamValueRegexp = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

// ParseAffiliateParams reads a promo link from the /b or /affiliates/ pages.
// All params must be present: they come from one generated link.
func (*ChaturbateChecker) ParseAffiliateParams(input string) (map[string]string, bool) {
	u, err := url.Parse(strings.TrimSpace(input))
	if err != nil || u.Scheme != "https" {
		return nil, false
	}
	if !isChaturbateAffiliateHost(u.Hostname()) {
		return nil, false
	}
	query := u.Query()
	out := make(map[string]string, len(chaturbateAffiliateParams))
	for _, name := range chaturbateAffiliateParams {
		value := query.Get(name)
		if !chaturbateAffiliateParamValueRegexp.MatchString(value) {
			return nil, false
		}
		out[name] = value
	}
	return out, true
}

// AffiliateID returns the campaign, the affiliate ID to show back.
func (*ChaturbateChecker) AffiliateID(params map[string]string) string {
	return params["campaign"]
}
