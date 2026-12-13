package checkers

import (
	"bytes"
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

	"github.com/bcmk/siren/v8/lib/cmdlib"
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
	// ids caches the models' IDs by nickname
	ids map[string]stripchatCachedID
}

// stripchatCachedID is the ID of the model with a nickname, or that there is none
type stripchatCachedID struct {
	id      int64
	found   bool
	expires time.Time
	// lastAccess is when a query last accessed the ID
	lastAccess time.Time
}

// stripchatIDTTL is how long a cached ID serves before it is due for a lookup,
// which checks it for a rename
const stripchatIDTTL = time.Hour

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
	c.ids = map[string]stripchatCachedID{}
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

type stripchatStatus struct {
	ID              int64  `json:"id"`
	Status          string `json:"status"`
	StatusChangedAt string `json:"statusChangedAt"`
}

type stripchatStatusesResponse struct {
	Statuses []stripchatStatus `json:"statuses"`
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

// QueryReliableStatuses looks up the models' IDs,
// then asks get-statuses about all of them in one request
func (c *StripchatChecker) QueryReliableStatuses(
	nicknames []string,
	extras Extras,
) (map[string]cmdlib.StreamerInfoWithStatus, error) {
	requested := false
	// min_request_interval_ms paces each request, not just each status query
	pace := func() {
		if requested {
			time.Sleep(c.Cfg.MinRequestInterval())
		}
		requested = true
	}
	unknown := cmdlib.StreamerInfoWithStatus{Status: cmdlib.StatusUnknown}
	notFound := cmdlib.StreamerInfoWithStatus{Status: cmdlib.StatusNotFound}
	if extras&ExtraOfflineNotFound == 0 {
		notFound.Status = cmdlib.StatusOffline | cmdlib.StatusNotFound
	}
	ids := c.modelIDs(nicknames, pace)
	statuses := make(map[string]cmdlib.StreamerInfoWithStatus, len(nicknames))
	var found []int64
	for _, nickname := range nicknames {
		id, ok := ids[nickname]
		switch {
		case !ok:
			statuses[nickname] = unknown
		case !id.found:
			statuses[nickname] = notFound
		default:
			found = append(found, id.id)
		}
	}
	if len(found) == 0 {
		return statuses, nil
	}
	pace()
	listed, err := c.queryStatuses(found)
	if err != nil {
		cmdlib.Lerr("%v", err)
	}
	listedByID := map[int64]stripchatStatus{}
	if listed != nil {
		for _, s := range listed.Statuses {
			listedByID[s.ID] = s
		}
	}
	var errs []error
	var online []string
	for _, nickname := range nicknames {
		id, ok := ids[nickname]
		if !ok || !id.found {
			continue
		}
		var info cmdlib.StreamerInfoWithStatus
		var err error
		switch s, ok := listedByID[id.id]; {
		case listed == nil:
			info = unknown
		case ok:
			info, err = stripchatOnlineStatus(s, extras)
			online = append(online, nickname)
		default:
			info, err = c.offlineStatus(nickname, id.id, extras, pace)
		}
		if err != nil {
			errs = append(errs, err)
		}
		statuses[nickname] = info
	}
	if extras&ExtraImages != 0 && len(online) > 0 {
		pace()
		images := c.queryProfileImages(online)
		for _, nickname := range online {
			info := statuses[nickname]
			info.ProfileImageURL = images[nickname]
			statuses[nickname] = info
		}
	}
	return statuses, errors.Join(errs...)
}

// modelIDs returns the models' IDs by nickname, leaving out the uncached ones it failed to look up.
// It looks up the nicknames it has not cached and the one whose ID expired first.
func (c *StripchatChecker) modelIDs(nicknames []string, pace func()) map[string]stripchatCachedID {
	now := time.Now()
	// Looking up one expired ID per query spreads the lookups; the others serve until their turn
	refresh := ""
	for _, nickname := range nicknames {
		cached, ok := c.ids[nickname]
		if ok && !now.Before(cached.expires) && (refresh == "" || cached.expires.Before(c.ids[refresh].expires)) {
			refresh = nickname
		}
	}
	ids := make(map[string]stripchatCachedID, len(nicknames))
	for _, nickname := range nicknames {
		cached, ok := c.ids[nickname]
		if !ok || nickname == refresh {
			pace()
			id, found, err := c.queryModelID(nickname)
			switch {
			case err == nil:
				cached = stripchatCachedID{id: id, found: found, expires: now.Add(stripchatIDTTL)}
			case ok:
				cmdlib.Lerr("%v", err)
				// A failed refresh leaves the expired ID cached, due after the other expired ones
				cached.expires = now
			default:
				cmdlib.Lerr("%v", err)
				continue
			}
		}
		cached.lastAccess = now
		c.ids[nickname] = cached
		ids[nickname] = cached
	}
	// Evict the IDs not accessed for a TTL
	maps.DeleteFunc(c.ids, func(_ string, id stripchatCachedID) bool {
		return !now.Before(id.lastAccess.Add(stripchatIDTTL))
	})
	return ids
}

// stripchatOnlineStatus is the status of a model that get-statuses lists
func stripchatOnlineStatus(s stripchatStatus, extras Extras) (cmdlib.StreamerInfoWithStatus, error) {
	online := cmdlib.StreamerInfoWithStatus{
		StreamerInfo: cmdlib.StreamerInfo{
			ImageURL: stripchatImageURL(s.ID),
			ShowKind: stripchatShowKind(s.Status),
		},
		Status: cmdlib.StatusOnline,
	}
	if extras&ExtraTimes == 0 || s.StatusChangedAt == "" {
		return online, nil
	}
	since, err := time.Parse(time.RFC3339, s.StatusChangedAt)
	if err != nil {
		return online, fmt.Errorf(
			"cannot parse the show kind's start: statusChangedAt = %q, %v",
			s.StatusChangedAt,
			err)
	}
	// A public-private switch resets statusChangedAt, so it is not when the model went online
	online.ShowKindSince = &since
	return online, nil
}

// offlineStatus is the status of a model missing from get-statuses: offline, idle or deleted
func (c *StripchatChecker) offlineStatus(
	nickname string,
	id int64,
	extras Extras,
	pace func(),
) (cmdlib.StreamerInfoWithStatus, error) {
	if extras&ExtraOfflineNotFound == 0 {
		return cmdlib.StreamerInfoWithStatus{Status: cmdlib.StatusOffline | cmdlib.StatusNotFound}, nil
	}
	pace()
	exists, err := c.queryModelExists(id)
	if err != nil {
		cmdlib.Lerr("cannot query status: model = %s, %v", nickname, err)
		return cmdlib.StreamerInfoWithStatus{Status: cmdlib.StatusUnknown}, nil
	}
	if !exists {
		return cmdlib.StreamerInfoWithStatus{Status: cmdlib.StatusNotFound}, nil
	}
	offline := cmdlib.StreamerInfoWithStatus{Status: cmdlib.StatusOffline}
	if extras&ExtraTimes != 0 {
		pace()
		end, err := c.queryWentOfflineAt(id)
		if err != nil {
			return offline, err
		}
		offline.WentOfflineAt = end
	}
	return offline, nil
}

// queryModelID looks up the ID of the model with the nickname, not found when there is none
func (c *StripchatChecker) queryModelID(nickname string) (id int64, found bool, err error) {
	endpoint := "https://stripchat.com/api/front/users/user-ids/" + url.PathEscape(nickname)
	resp, buf, err := cmdlib.OnlineQuery(endpoint, c.Client, c.Cfg.Headers)
	if err != nil {
		return 0, false, fmt.Errorf("cannot query status: model = %s, url = %s, %v", nickname, endpoint, err)
	}
	cmdlib.Ldbg("query status: url = %s, status = %d", endpoint, resp.StatusCode)
	switch resp.StatusCode {
	case 404:
		return 0, false, nil
	case 200:
	default:
		return 0, false, fmt.Errorf(
			"unexpected query status: model = %s, url = %s, status = %d",
			nickname,
			endpoint,
			resp.StatusCode)
	}
	user := &stripchatUserIDResponse{}
	if err := json.Unmarshal(buf.Bytes(), user); err != nil {
		cmdlib.Ldbg("response: %s", buf.String())
		return 0, false, fmt.Errorf("cannot parse response: model = %s, url = %s, %v", nickname, endpoint, err)
	}
	// An old nickname of a renamed model resolves to the renamed account
	if user.NewUsername != "" {
		return 0, false, nil
	}
	return user.ID, true, nil
}

// queryStatuses asks get-statuses about the models, which lists the online ones alone
func (c *StripchatChecker) queryStatuses(ids []int64) (*stripchatStatusesResponse, error) {
	endpoint := "https://stripchat.com/api/front/models/get-statuses"
	body, err := json.Marshal(struct {
		IDs []int64 `json:"ids"`
	}{ids})
	cmdlib.CheckErr(err)
	req, err := http.NewRequest("POST", endpoint, bytes.NewReader(body))
	cmdlib.CheckErr(err)
	for _, h := range c.Cfg.Headers {
		req.Header.Set(h[0], h[1])
	}
	req.Header.Set("Content-Type", "application/json")
	resp, buf, err := cmdlib.OnlineRequest(req, c.Client)
	if err != nil {
		return nil, fmt.Errorf("cannot query statuses: url = %s, %v", endpoint, err)
	}
	cmdlib.Ldbg("query status: url = %s, status = %d", endpoint, resp.StatusCode)
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("unexpected query status: url = %s, status = %d", endpoint, resp.StatusCode)
	}
	statuses := &stripchatStatusesResponse{}
	if err := json.Unmarshal(buf.Bytes(), statuses); err != nil {
		cmdlib.Ldbg("response: %s", buf.String())
		return nil, fmt.Errorf("cannot parse response: url = %s, %v", endpoint, err)
	}
	return statuses, nil
}

// queryModelExists asks the users endpoint whether the account is a model,
// neither deleted nor blocked
func (c *StripchatChecker) queryModelExists(id int64) (bool, error) {
	endpoint := fmt.Sprintf("https://stripchat.com/api/front/v2/users/%d", id)
	resp, buf, err := cmdlib.OnlineQuery(endpoint, c.Client, c.Cfg.Headers)
	if err != nil {
		return false, fmt.Errorf("cannot query the user: url = %s, %v", endpoint, err)
	}
	cmdlib.Ldbg("query status: url = %s, status = %d", endpoint, resp.StatusCode)
	switch resp.StatusCode {
	case 404:
		return false, nil
	case 200:
	default:
		return false, fmt.Errorf("unexpected query status: url = %s, status = %d", endpoint, resp.StatusCode)
	}
	profile := &stripchatUserResponse{}
	if err := json.Unmarshal(buf.Bytes(), profile); err != nil {
		cmdlib.Ldbg("response: %s", buf.String())
		return false, fmt.Errorf("cannot parse response: url = %s, %v", endpoint, err)
	}
	return profile.Item.IsModel && !profile.Item.IsDeleted && !profile.Item.IsBlocked, nil
}

// queryWentOfflineAt queries the model's cam for when its last stream ended
func (c *StripchatChecker) queryWentOfflineAt(id int64) (*time.Time, error) {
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

// queryProfileImages looks up online models' profile images in the models endpoint, by nickname
func (c *StripchatChecker) queryProfileImages(nicknames []string) map[string]string {
	models, err := c.queryModels(c.Cfg.UsersOnlineEndpoint, nicknames)
	if err != nil {
		cmdlib.Lerr("cannot query the profile images: models = %v, %v", nicknames, err)
		return nil
	}
	images := map[string]string{}
	for _, m := range models {
		images[strings.ToLower(m.Username)] = m.PreviewURL
	}
	return images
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
