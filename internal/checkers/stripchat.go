package checkers

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bcmk/siren/v7/lib/cmdlib"
)

// StripchatCheckerConfig holds the user_id and online URL.
type StripchatCheckerConfig struct {
	BaseCheckerConfig   `mapstructure:",squash"`
	UsersOnlineEndpoint string        `mapstructure:"users_online_endpoint"`
	UserID              cmdlib.Secret `mapstructure:"user_id"`
	Headers             [][2]string   `mapstructure:"headers"`
}

func (c *StripchatCheckerConfig) validate() error {
	if err := c.validateBase(); err != nil {
		return err
	}
	if c.UserID == "" {
		return errors.New("configure user_id")
	}
	if c.UsersOnlineEndpoint == "" {
		return errors.New("configure users_online_endpoint")
	}
	return nil
}

// StripchatChecker implements a checker for Stripchat
type StripchatChecker struct {
	BaseChecker[*StripchatCheckerConfig]
}

var _ Checker = &StripchatChecker{}

// Site returns the site name.
func (*StripchatChecker) Site() string { return "stripchat" }

var stripchatModelRegexp = regexp.MustCompile(
	`^(?:https?://)?(?:[a-z]+\.)?(?:stripchat|xhamsterlive)\.com/([a-z0-9\-_@]+)(?:/(?:profile|timeline))?/?(?:\?.*)?$`)

// NicknamePreprocessing extracts the nickname from a link and lowercases it
func (c *StripchatChecker) NicknamePreprocessing(name string) string {
	name = strings.ToLower(name)
	if m := stripchatModelRegexp.FindStringSubmatch(name); len(m) == 2 {
		return m[1]
	}
	return name
}

// Init loads stripchat-checker.json.
func (c *StripchatChecker) Init(checkerCfgPath string) error {
	if err := c.ensureUninitialised(); err != nil {
		return err
	}
	cfg := &StripchatCheckerConfig{}
	if err := readCheckerConfig(cfg, c.Site(), checkerCfgPath); err != nil {
		return err
	}
	c.BaseChecker = NewBaseChecker(cfg)
	return nil
}

type stripchatModel struct {
	Username     string `json:"username"`
	SnapshotURL  string `json:"snapshotUrl"`
	PreviewURL   string `json:"previewUrl"`
	Status       string `json:"status"`
	ViewersCount int    `json:"viewersCount"`
}

type stripchatResponse struct {
	Total  int              `json:"total"`
	Models []stripchatModel `json:"models"`
}

type onlineModel struct {
	Username string `json:"username"`
	Status   string `json:"status"`
}

type onlineResponse struct {
	Models map[int64]onlineModel `json:"models"`
}

type stripchatUserIDResponse struct {
	ID          int64  `json:"id"`
	NewUsername string `json:"newUsername"`
}

type stripchatUserResponse struct {
	Item struct {
		IsModel   bool `json:"isModel"`
		IsDeleted bool `json:"isDeleted"`
		IsBlocked bool `json:"isBlocked"`
	} `json:"item"`
}

type stripchatCamResponse struct {
	User struct {
		User struct {
			Status     string     `json:"status"`
			WentIdleAt *time.Time `json:"wentIdleAt"`
		} `json:"user"`
	} `json:"user"`
}

type stripchatStatusesResponse struct {
	Statuses []struct {
		ID              int64  `json:"id"`
		Status          string `json:"status"`
		StatusChangedAt string `json:"statusChangedAt"`
	} `json:"statuses"`
}

func stripchatShowKind(status string) cmdlib.ShowKind {
	switch status {
	case "public":
		return cmdlib.ShowPublic
	case "groupShow":
		return cmdlib.ShowGroup
	case "p2p", "p2pVoice", "private", "virtualPrivate":
		return cmdlib.ShowPrivate
	}
	return cmdlib.ShowUnknown
}

// stripchatImageURL returns the latest snapshot, which the CDN serves for any recent timestamp
func stripchatImageURL(id int64) string {
	return fmt.Sprintf("https://img.doppiocdn.com/thumbs/%d/%d", time.Now().Unix(), id)
}

// QueryReliableStatuses queries each streamer's status
func (c *StripchatChecker) QueryReliableStatuses(
	nicknames []string,
	extras Extras,
) (map[string]cmdlib.StreamerInfoWithStatus, error) {
	return queryStreamersOneByOne(nicknames, extras, c.Cfg.MinRequestInterval(), c.queryStreamer)
}

// queryStreamer checks Stripchat model status
func (c *StripchatChecker) queryStreamer(modelID string, extras Extras) (cmdlib.StreamerInfoWithStatus, error) {
	// Look up the model's ID, then its status among live models
	unknown := cmdlib.StreamerInfoWithStatus{Status: cmdlib.StatusUnknown}
	notFound := cmdlib.StreamerInfoWithStatus{Status: cmdlib.StatusNotFound}
	offlineOrNotFound := cmdlib.StreamerInfoWithStatus{Status: cmdlib.StatusOffline | cmdlib.StatusNotFound}
	if extras&ExtraOfflineNotFound == 0 {
		notFound = offlineOrNotFound
	}

	endpoint := "https://stripchat.com/api/front/users/user-ids/" + url.PathEscape(modelID)
	resp, buf, err := cmdlib.OnlineQuery(endpoint, c.Client, c.Cfg.Headers)
	if err != nil {
		cmdlib.Lerr("cannot query status: model = %s, url = %s, %v", modelID, endpoint, err)
		return unknown, nil
	}
	cmdlib.Ldbg("query status: url = %s, status = %d", endpoint, resp.StatusCode)
	switch resp.StatusCode {
	case 404:
		return notFound, nil
	case 200:
	default:
		cmdlib.Lerr("unexpected query status: model = %s, url = %s, status = %d", modelID, endpoint, resp.StatusCode)
		return unknown, nil
	}
	user := &stripchatUserIDResponse{}
	if err := json.Unmarshal(buf.Bytes(), user); err != nil {
		cmdlib.Lerr("cannot parse response: model = %s, url = %s, %v", modelID, endpoint, err)
		cmdlib.Ldbg("response: %s", buf.String())
		return unknown, nil
	}
	// An old nickname of a renamed model resolves to the renamed account
	if user.NewUsername != "" {
		return notFound, nil
	}

	// min_request_interval_ms paces each request, not just each status query
	time.Sleep(c.Cfg.MinRequestInterval())
	endpoint = "https://stripchat.com/api/front/models/get-statuses"
	req, err := http.NewRequest("POST", endpoint, strings.NewReader(fmt.Sprintf(`{"ids":[%d]}`, user.ID)))
	cmdlib.CheckErr(err)
	for _, h := range c.Cfg.Headers {
		req.Header.Set(h[0], h[1])
	}
	req.Header.Set("Content-Type", "application/json")
	resp, buf, err = cmdlib.OnlineRequest(req, c.Client)
	if err != nil {
		cmdlib.Lerr("cannot query status: model = %s, url = %s, %v", modelID, endpoint, err)
		return unknown, nil
	}
	cmdlib.Ldbg("query status: url = %s, status = %d", endpoint, resp.StatusCode)
	if resp.StatusCode != 200 {
		cmdlib.Lerr("unexpected query status: model = %s, url = %s, status = %d", modelID, endpoint, resp.StatusCode)
		return unknown, nil
	}
	statuses := &stripchatStatusesResponse{}
	if err := json.Unmarshal(buf.Bytes(), statuses); err != nil {
		cmdlib.Lerr("cannot parse response: model = %s, url = %s, %v", modelID, endpoint, err)
		cmdlib.Ldbg("response: %s", buf.String())
		return unknown, nil
	}
	for _, s := range statuses.Statuses {
		if s.ID == user.ID {
			online := cmdlib.StreamerInfoWithStatus{
				StreamerInfo: cmdlib.StreamerInfo{
					ImageURL: stripchatImageURL(user.ID),
					ShowKind: stripchatShowKind(s.Status),
				},
				Status: cmdlib.StatusOnline,
			}
			if extras&ExtraTimes != 0 && s.StatusChangedAt != "" {
				since, err := time.Parse(time.RFC3339, s.StatusChangedAt)
				if err != nil {
					return online, fmt.Errorf(
						"cannot parse the show kind's start: statusChangedAt = %q, %v",
						s.StatusChangedAt,
						err)
				}
				// A public-private switch resets statusChangedAt, so it is not when the model went online
				online.ShowKindSince = &since
			}
			if extras&ExtraImages != 0 {
				online.ProfileImageURL = c.queryProfileImage(modelID)
			}
			return online, nil
		}
	}
	// Offline and idle models are missing from the statuses, as are deleted ones
	if extras&ExtraOfflineNotFound == 0 {
		return offlineOrNotFound, nil
	}
	time.Sleep(c.Cfg.MinRequestInterval())
	endpoint = fmt.Sprintf("https://stripchat.com/api/front/v2/users/%d", user.ID)
	resp, buf, err = cmdlib.OnlineQuery(endpoint, c.Client, c.Cfg.Headers)
	if err != nil {
		cmdlib.Lerr("cannot query status: model = %s, url = %s, %v", modelID, endpoint, err)
		return unknown, nil
	}
	cmdlib.Ldbg("query status: url = %s, status = %d", endpoint, resp.StatusCode)
	switch resp.StatusCode {
	case 404:
		return notFound, nil
	case 200:
	default:
		cmdlib.Lerr("unexpected query status: model = %s, url = %s, status = %d", modelID, endpoint, resp.StatusCode)
		return unknown, nil
	}
	profile := &stripchatUserResponse{}
	if err := json.Unmarshal(buf.Bytes(), profile); err != nil {
		cmdlib.Lerr("cannot parse response: model = %s, url = %s, %v", modelID, endpoint, err)
		cmdlib.Ldbg("response: %s", buf.String())
		return unknown, nil
	}
	if !profile.Item.IsModel || profile.Item.IsDeleted || profile.Item.IsBlocked {
		return notFound, nil
	}
	offline := cmdlib.StreamerInfoWithStatus{Status: cmdlib.StatusOffline}
	if extras&ExtraTimes != 0 {
		end, err := c.queryWentOfflineAt(user.ID)
		if err != nil {
			return offline, err
		}
		offline.WentOfflineAt = end
	}
	return offline, nil
}

// queryWentOfflineAt queries the model's cam for when its last stream ended
func (c *StripchatChecker) queryWentOfflineAt(id int64) (*time.Time, error) {
	time.Sleep(c.Cfg.MinRequestInterval())
	endpoint := fmt.Sprintf("https://stripchat.com/api/front/v2/models/%d/cam", id)
	resp, buf, err := cmdlib.OnlineQuery(endpoint, c.Client, c.Cfg.Headers)
	if err != nil {
		return nil, fmt.Errorf("cannot query the cam: url = %s, %v", endpoint, err)
	}
	cmdlib.Ldbg("query status: url = %s, status = %d", endpoint, resp.StatusCode)
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("unexpected cam status: url = %s, status = %d", endpoint, resp.StatusCode)
	}
	cam := &stripchatCamResponse{}
	if err := json.Unmarshal(buf.Bytes(), cam); err != nil {
		cmdlib.Ldbg("response: %s", buf.String())
		return nil, fmt.Errorf("cannot parse the cam: url = %s, %v", endpoint, err)
	}
	return stripchatWentOfflineAt(cam), nil
}

// stripchatWentOfflineAt reads when an offline model's last stream ended.
// It skips a cam gone live since get-statuses, which lags the cam by seconds.
func stripchatWentOfflineAt(cam *stripchatCamResponse) *time.Time {
	u := cam.User.User
	if u.Status != "off" && u.Status != "idle" {
		return nil
	}
	// statusChangedAt moves on every switch between idle and off
	return u.WentIdleAt
}

func (c *StripchatChecker) checkOnlyOnline() (map[string]cmdlib.StreamerInfo, error) {
	endpoint := c.Cfg.UsersOnlineEndpoint
	userID := string(c.Cfg.UserID)
	streamers := map[string]cmdlib.StreamerInfo{}

	request, err := url.Parse(endpoint + "/online")
	if err != nil {
		return nil, fmt.Errorf("cannot parse endpoint %q", endpoint)
	}

	q := request.Query()
	q.Set("userId", userID)

	request.RawQuery = q.Encode()

	resp, buf, err := cmdlib.OnlineQuery(request.String(), c.Client, c.Cfg.Headers)
	if err != nil {
		return nil, fmt.Errorf("cannot send a query, %v", err)
	}
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("query status %d", resp.StatusCode)
	}
	parsed := &onlineResponse{}
	err = json.Unmarshal(buf.Bytes(), parsed)
	if err != nil {
		cmdlib.Ldbg("response: %s", buf.String())
		return nil, fmt.Errorf("cannot parse response, %v", err)
	}
	cmdlib.Ldbg("models count in the response: %d", len(parsed.Models))
	// Every online model, with an image and show kind in case the models endpoint omits it
	for id, m := range parsed.Models {
		if m.Username != "" {
			modelID := strings.ToLower(m.Username)
			if _, ok := streamers[modelID]; !ok {
				streamers[modelID] = cmdlib.StreamerInfo{
					ImageURL: stripchatImageURL(id),
					ShowKind: stripchatShowKind(m.Status),
				}
			}
		}
	}
	return streamers, nil
}

// queryProfileImage looks up an online model's profile image in the models endpoint, empty for none
func (c *StripchatChecker) queryProfileImage(modelID string) string {
	// min_request_interval_ms paces each request, not just each status query
	time.Sleep(c.Cfg.MinRequestInterval())
	models, err := c.queryModels(c.Cfg.UsersOnlineEndpoint, []string{modelID})
	if err != nil {
		cmdlib.Lerr("cannot query the profile image: model = %s, %v", modelID, err)
		return ""
	}
	for _, m := range models {
		if strings.EqualFold(m.Username, modelID) {
			return m.PreviewURL
		}
	}
	return ""
}

// queryModels asks the models endpoint about the online models of the given nicknames
func (c *StripchatChecker) queryModels(endpoint string, nicknames []string) ([]stripchatModel, error) {
	request, err := url.Parse(endpoint)
	if err != nil {
		return nil, fmt.Errorf("cannot parse endpoint %q", endpoint)
	}
	q := request.Query()
	q.Set("userId", string(c.Cfg.UserID))
	q.Set("modelsList", strings.Join(nicknames, ","))
	q.Set("strict", "1")
	// Without status, the endpoint returns public models only
	q.Set("status", "public,groupShow,private,p2p,p2pVoice,virtualPrivate")
	// Otherwise the endpoint hides models geobanned where the bot runs
	q.Set("applyGeobans", "0")
	q.Set("limit", strconv.Itoa(len(nicknames)))
	request.RawQuery = q.Encode()

	resp, buf, err := cmdlib.OnlineQuery(request.String(), c.Client, c.Cfg.Headers)
	if err != nil {
		return nil, fmt.Errorf("cannot send a query, %v", err)
	}
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("query status %d", resp.StatusCode)
	}
	parsed := &stripchatResponse{}
	if err := json.Unmarshal(buf.Bytes(), parsed); err != nil {
		cmdlib.Ldbg("response: %s", buf.String())
		return nil, fmt.Errorf("cannot parse response, %v", err)
	}
	cmdlib.Ldbg("models count in the response: %d", len(parsed.Models))
	return parsed.Models, nil
}

// QueryOnlineStreamers returns Stripchat online models
func (c *StripchatChecker) QueryOnlineStreamers() (map[string]cmdlib.StreamerInfo, error) {
	endpoint := c.Cfg.UsersOnlineEndpoint
	streamers, err := c.checkOnlyOnline()
	if err != nil {
		return nil, fmt.Errorf("cannot check online models, %v", err)
	}
	// This is the actual limit, although the documentation states 1000
	limitK := 400
	chunkIter := slices.Chunk(slices.Collect(maps.Keys(streamers)), limitK)
	for chunk := range chunkIter {
		models, err := c.queryModels(endpoint, chunk)
		if err != nil {
			return nil, err
		}
		for _, m := range models {
			if m.Username != "" {
				modelID := strings.ToLower(m.Username)
				viewers := m.ViewersCount
				streamers[modelID] = cmdlib.StreamerInfo{
					ImageURL:        m.SnapshotURL,
					ProfileImageURL: m.PreviewURL,
					Viewers:         &viewers,
					ShowKind:        stripchatShowKind(m.Status),
				}
			}
		}
	}
	if len(streamers) == 0 {
		return nil, errors.New("zero online models reported")
	}
	return streamers, nil
}

// QueryFixedListOnlineStreamers is not implemented for online list checkers
func (c *StripchatChecker) QueryFixedListOnlineStreamers([]string, cmdlib.CheckMode) (map[string]cmdlib.StreamerInfo, error) {
	return nil, ErrNotImplemented
}

// Capabilities lists the surfaces Stripchat exposes for dispatch.
func (*StripchatChecker) Capabilities() Capabilities {
	return Capabilities{
		SupportsQueryOnlineStreamers:          true,
		SupportsQueryFixedListOnlineStreamers: false,
		SupportsQueryFixedListStatuses:        false,
		SupportsQueryReliableStatuses:         true,
		SupportsExtraTimes:                    true,
		SupportsCLI:                           true,
		SupportsCustomAffiliateLink:           true,
	}
}

// stripchatReferrerParam names who an affiliate link credits when it carries no affiliate ID.
// stripchatStreamerReferrer is both the keyword a chat sends and the value the link carries:
// the redirect behind the affiliate base turns it into the site's referral form.
const (
	stripchatReferrerParam    = "referrer"
	stripchatStreamerReferrer = "streamer"
)

// stripchatUserIDParam is the affiliate identity a StripCash link must carry.
const stripchatUserIDParam = "userId"

// The fields kept beside the identity; anything else the pasted link carries is dropped.
// An affiliate names these, so they hold arbitrary text and only their length is bounded:
// the query encodes whatever they say, and the link escapes it.
var stripchatAffiliateParams = []string{"campaignId", "creativeId", "sourceId", "memberId"}

const stripchatAffiliateParamValueMaxLen = 256

var stripchatUserIDRegexp = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

// ParseAffiliateParams reads either identity a chat can claim: the streamer keyword,
// which credits the model an alert names through the follow-me link Stripchat pays them for,
// or the Final url the StripCash links builder writes.
func (*StripchatChecker) ParseAffiliateParams(input string) (map[string]string, bool) {
	input = strings.TrimSpace(input)
	if strings.EqualFold(input, stripchatStreamerReferrer) {
		return map[string]string{stripchatReferrerParam: stripchatStreamerReferrer}, true
	}
	u, err := url.Parse(input)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" {
		return nil, false
	}
	query := u.Query()
	userID := query.Get(stripchatUserIDParam)
	if !stripchatUserIDRegexp.MatchString(userID) {
		return nil, false
	}
	out := map[string]string{stripchatUserIDParam: userID}
	for _, name := range stripchatAffiliateParams {
		value := query.Get(name)
		if value == "" {
			continue
		}
		if utf8.RuneCountInString(value) > stripchatAffiliateParamValueMaxLen {
			return nil, false
		}
		out[name] = value
	}
	return out, true
}

// AffiliateID returns the userId, the StripCash ID to show back.
// A chat crediting the streamer has none.
func (*StripchatChecker) AffiliateID(params map[string]string) string {
	return params[stripchatUserIDParam]
}
