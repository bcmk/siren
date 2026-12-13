package checkers

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/bcmk/siren/v8/lib/cmdlib"
)

// Cam4Checker implements a checker for CAM4
type Cam4Checker struct {
	BaseChecker[*SimpleCheckerConfig]
}

var _ Checker = &Cam4Checker{}

// Site returns the site name.
func (*Cam4Checker) Site() string { return "cam4" }

// Init loads cam4-checker.json.
func (c *Cam4Checker) Init(checkerCfgPath string) error {
	if err := c.ensureUninitialised(); err != nil {
		return err
	}
	cfg := &SimpleCheckerConfig{}
	if err := readCheckerConfig(cfg, c.Site(), checkerCfgPath); err != nil {
		return err
	}
	c.BaseChecker = NewBaseChecker(cfg)
	return nil
}

// Cam4ModelIDRegexp is a regular expression to check model IDs
var Cam4ModelIDRegexp = regexp.MustCompile(`^[a-z0-9_]+$`)

var cam4ModelOrLinkRegexp = regexp.MustCompile(`^(?:https?://)?cam4\.com/([A-Za-z0-9_]+)(?:[/?].*)?$`)

// NicknamePreprocessing preprocesses nickname to canonical form
func (c *Cam4Checker) NicknamePreprocessing(name string) string {
	m := cam4ModelOrLinkRegexp.FindStringSubmatch(name)
	if len(m) == 2 {
		name = m[1]
	}
	return strings.ToLower(name)
}

// NicknameRegexp returns the regular expression to validate model IDs
func (c *Cam4Checker) NicknameRegexp() *regexp.Regexp {
	return Cam4ModelIDRegexp
}

type cam4Model struct {
	Nickname     string `json:"nickname"`
	ThumbBig     string `json:"thumb_big"`
	ProfileThumb string `json:"profile_thumb"`
	Viewers      int    `json:"viewers"`
	ShowType     string `json:"show_type"`
}

type cam4Response struct {
	Online        bool  `json:"online"`
	LastBroadcast int64 `json:"lastBroadcast"` // when the model last went online, Unix ms
	// AvatarURL is the model's own image, set even where profileImageUrl is a default card.
	AvatarURL string `json:"avatarUrl"`
}

// QueryReliableStatuses queries each model's status
func (c *Cam4Checker) QueryReliableStatuses(
	nicknames []string,
	extras Extras,
) (map[string]cmdlib.StreamerInfoWithStatus, error) {
	return queryStreamersOneByOne(nicknames, extras, c.Cfg.MinRequestInterval(), c.queryStreamer)
}

// queryStreamer checks CAM4 model status
func (c *Cam4Checker) queryStreamer(modelID string, extras Extras) (cmdlib.StreamerInfoWithStatus, error) {
	url := fmt.Sprintf("https://www.cam4.com/rest/v1.0/profile/%s/info", modelID)
	resp := c.DoGetRequest(url, c.Cfg.Headers)
	if resp == nil {
		return cmdlib.StreamerInfoWithStatus{Status: cmdlib.StatusUnknown}, nil
	}
	defer cmdlib.CloseBody(resp.Body)
	if resp.StatusCode == 404 {
		return cmdlib.StreamerInfoWithStatus{Status: cmdlib.StatusNotFound}, nil
	}
	buf := bytes.Buffer{}
	_, err := buf.ReadFrom(resp.Body)
	if err != nil {
		cmdlib.Lerr("cannot read response for model %s, %v", modelID, err)
		return cmdlib.StreamerInfoWithStatus{Status: cmdlib.StatusUnknown}, nil
	}
	parsed := &cam4Response{}
	err = json.Unmarshal(buf.Bytes(), parsed)
	if err != nil {
		cmdlib.Lerr("cannot parse response for model %s, %v", modelID, err)
		cmdlib.Ldbg("response: %s", buf.String())
		return cmdlib.StreamerInfoWithStatus{Status: cmdlib.StatusUnknown}, nil
	}
	info := cam4ModelInfo(modelID, parsed)
	if extras&ExtraTimes != 0 {
		info.WentOnlineAt = cam4WentOnlineAt(parsed)
	}
	return info, nil
}

// cam4ModelInfo is what a model's profile info tells of them.
// An online model gets their live snapshot, which CAM4 serves by nickname, and their avatar.
func cam4ModelInfo(modelID string, parsed *cam4Response) cmdlib.StreamerInfoWithStatus {
	info := cmdlib.StreamerInfoWithStatus{Status: cmdlib.StatusOffline}
	if parsed.Online {
		info.Status = cmdlib.StatusOnline
		info.ImageURL = "https://snapshots.xcdnpro.com/thumbnails/" + modelID
		info.ProfileImageURL = parsed.AvatarURL
	}
	return info
}

// cam4WentOnlineAt reads lastBroadcast; CAM4 never tells when the model went offline
func cam4WentOnlineAt(parsed *cam4Response) *time.Time {
	if parsed.LastBroadcast <= 0 {
		return nil
	}
	start := time.UnixMilli(parsed.LastBroadcast)
	return &start
}

// cam4ProfileImage returns the model's profile image, empty for CAM4's shared default cards.
func cam4ProfileImage(profileThumb string) string {
	if strings.Contains(profileThumb, "/web/images/defaults/") {
		return ""
	}
	return profileThumb
}

func cam4ShowKind(showType string) cmdlib.ShowKind {
	switch showType {
	case "NORMAL":
		return cmdlib.ShowPublic
	case "GROUP_SHOW_SELLING_TICKETS":
		return cmdlib.ShowGroup
	case "PRIVATE_SHOW":
		return cmdlib.ShowPrivate
	}
	return cmdlib.ShowUnknown
}

// QueryOnlineStreamers returns CAM4 online models
func (c *Cam4Checker) QueryOnlineStreamers() (map[string]cmdlib.StreamerInfo, error) {
	streamers := map[string]cmdlib.StreamerInfo{}
	resp, buf, err := cmdlib.OnlineQuery(c.Cfg.UsersOnlineEndpoint, c.Client, c.Cfg.Headers)
	if err != nil {
		return nil, fmt.Errorf("cannot send a query, %v", err)
	}
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("query status, %d", resp.StatusCode)
	}
	var parsed []cam4Model
	err = json.Unmarshal(buf.Bytes(), &parsed)
	if err != nil {
		cmdlib.Ldbg("response: %s", buf.String())
		return nil, fmt.Errorf("cannot parse response, %v", err)
	}
	for _, m := range parsed {
		modelID := strings.ToLower(m.Nickname)
		viewers := m.Viewers
		streamers[modelID] = cmdlib.StreamerInfo{
			ImageURL:        m.ThumbBig,
			ProfileImageURL: cam4ProfileImage(m.ProfileThumb),
			Viewers:         &viewers,
			ShowKind:        cam4ShowKind(m.ShowType),
		}
	}
	if len(streamers) == 0 {
		return nil, errors.New("zero online models reported")
	}
	return streamers, nil
}

// QueryFixedListOnlineStreamers is not implemented for online list checkers
func (c *Cam4Checker) QueryFixedListOnlineStreamers([]string, cmdlib.CheckMode) (map[string]cmdlib.StreamerInfo, error) {
	return nil, ErrNotImplemented
}

// Capabilities lists the surfaces CAM4 exposes for dispatch.
func (*Cam4Checker) Capabilities() Capabilities {
	return Capabilities{
		SupportsQueryOnlineStreamers:          true,
		SupportsQueryFixedListOnlineStreamers: false,
		SupportsQueryFixedListStatuses:        false,
		SupportsQueryReliableStatuses:         true,
		SupportsExtraTimes:                    true,
		SupportsCLI:                           true,
	}
}
