package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	goimage "image"
	"image/jpeg"
	"image/png"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	texttemplate "text/template"
	"time"

	"github.com/go-telegram/bot"

	"github.com/bcmk/siren/v7/internal/botconfig"
	"github.com/bcmk/siren/v7/internal/db"
	"github.com/bcmk/siren/v7/lib/cmdlib"
)

const (
	photoSent = `{"ok":true,"result":{"message_id":1,"chat":{"id":1,"type":"private"},"photo":[` +
		`{"file_id":"small","file_unique_id":"s","width":90,"height":51},` +
		`{"file_id":"large","file_unique_id":"l","width":640,"height":360}]}}`
	textSent      = `{"ok":true,"result":{"message_id":2,"chat":{"id":1,"type":"private"},"text":"text"}}`
	unknownFileID = `{"ok":false,"error_code":400,"description":"Bad Request: wrong file identifier/HTTP URL specified"}`
	chatNotFound  = `{"ok":false,"error_code":400,"description":"Bad Request: chat not found"}`
)

// mockTelegram plays scripted replies and records each request: an upload, an id, or text.
type mockTelegram struct {
	replies []mockReply
	chats   []string
	sent    []string
	texts   []string
	uploads []string
}

// mockReply is the API's answer, or a transport failure when err is set.
type mockReply struct {
	body string
	err  error
}

func (m *mockTelegram) Do(req *http.Request) (*http.Response, error) {
	if err := req.ParseMultipartForm(1 << 20); err != nil {
		return nil, err
	}
	m.chats = append(m.chats, req.MultipartForm.Value["chat_id"][0])
	switch {
	case strings.HasSuffix(req.URL.Path, "/sendMessage"):
		m.sent = append(m.sent, "text")
		m.texts = append(m.texts, req.MultipartForm.Value["text"][0])
	case req.MultipartForm.File["photo"] != nil:
		m.sent = append(m.sent, "upload")
		file, err := req.MultipartForm.File["photo"][0].Open()
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(file)
		if err != nil {
			return nil, err
		}
		m.uploads = append(m.uploads, string(data))
	default:
		m.sent = append(m.sent, req.MultipartForm.Value["photo"][0])
	}
	if len(m.replies) == 0 {
		return nil, errors.New("no reply scripted")
	}
	r := m.replies[0]
	m.replies = m.replies[1:]
	if r.err != nil {
		return nil, r.err
	}
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(r.body))}, nil
}

func newBotOn(t *testing.T, telegram *mockTelegram) *bot.Bot {
	b, err := bot.New("token", bot.WithHTTPClient(time.Minute, telegram), bot.WithSkipGetMe())
	if err != nil {
		t.Fatalf("cannot build the bot: %v", err)
	}
	return b
}

// pngImage is an image as a site serves it.
func pngImage(t *testing.T) []byte {
	var buf bytes.Buffer
	if err := png.Encode(&buf, goimage.NewGray(goimage.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// A downloaded image goes scaled down when that makes it smaller or makes it fit Telegram's limits.
// One Telegram would refuse, even scaled, fails.
func TestDownloadedImageFitsTelegram(t *testing.T) {
	t.Parallel()
	encoded := func(img goimage.Image) []byte {
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	gray := func(width, height int) []byte { return encoded(goimage.NewGray(goimage.Rect(0, 0, width, height))) }
	tests := []struct {
		name       string
		body       []byte
		wantOK     bool
		wantScaled bool
	}{
		// Small enough that the server sends a Content-Length, so the read is pre-sized
		{"a small image", pngImage(t), true, false},
		{"an ordinary image", gray(1200, 1600), true, false},
		{"a big image its scaling would make bigger", gray(4284, 3213), true, false},
		{"a big image its scaling makes smaller", noisyJPEG(t), true, true},
		{"one over Telegram's width plus height", gray(9000, 1100), true, true},
		{"one over Telegram's width plus height, too big to scale", pngStart(9000, 1100), false, false},
		{"one wider than Telegram's ratio", gray(2100, 100), false, false},
		{"one taller than Telegram's ratio", gray(100, 2100), false, false},
		{"a body over Telegram's size", make([]byte, maxImageBytes+1), false, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
				_, _ = rw.Write(tc.body)
			}))
			defer srv.Close()
			w := &worker{client: srv.Client()}
			data, err := w.downloadImage(srv.URL)
			if err == nil {
				data, _, err = fitImage(srv.URL, data)
			}
			if (err == nil) != tc.wantOK {
				t.Fatalf("error = %v, want success %t", err, tc.wantOK)
			}
			if scaled := err == nil && !bytes.Equal(data, tc.body); scaled != tc.wantScaled {
				t.Errorf("scaled = %t, want %t", scaled, tc.wantScaled)
			}
		})
	}
}

// noisyJPEG is a 2600x400 JPEG of noise at quality 100, which its scaling makes smaller.
func noisyJPEG(t *testing.T) []byte {
	img := goimage.NewGray(goimage.Rect(0, 0, 2600, 400))
	rng := rand.New(rand.NewPCG(1, 2))
	for i := range img.Pix {
		img.Pix[i] = uint8(rng.UintN(256))
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 100}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// A scaled download logs its scaling's time apart from the download's,
// and the bytes it caches hold no spare buffer.
func TestScaledDownload(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		telegram := &mockTelegram{replies: []mockReply{{body: photoSent}}}
		w, users := photoSendWorker(t, telegram, 101)
		w.imageTransport.data = noisyJPEG(t)
		sendImages(w, users, []*image{{key: imagesURL + "/a.jpg"}}, 1)
		scalings := count(w.mockDB.performanceLog, func(p mockPerformanceLog) bool {
			_, scaled := p.data["scale_ms"]
			return p.kind == db.PerformanceLogImageDownload && scaled
		})
		if scalings != 1 {
			t.Errorf("scalings logged = %d, want 1", scalings)
		}
		cached := w.imageDownloader.images[imagesURL+"/a.jpg"].data
		if hasSpareRoom(cached) {
			t.Errorf("the cache holds %d bytes for an image of %d", cap(cached), len(cached))
		}
	})
}

// pngStart is a PNG's start up to its header, of a 16-bit RGBA image of the size.
func pngStart(width, height uint32) []byte {
	header := []byte("IHDR")
	header = binary.BigEndian.AppendUint32(header, width)
	header = binary.BigEndian.AppendUint32(header, height)
	// 16 bits a sample, RGBA, then the default compression, filter and interlace
	header = append(header, 16, 6, 0, 0, 0)
	b := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\x0d")
	b = append(b, header...)
	return binary.BigEndian.AppendUint32(b, crc32.ChecksumIEEE(header))
}

// A download's cached bytes hold no spare buffer, however its read grew it.
func TestCachedDownloadHoldsNoSpareBuffer(t *testing.T) {
	t.Parallel()
	img := goimage.NewGray(goimage.Rect(0, 0, 600, 600))
	rng := rand.New(rand.NewPCG(1, 2))
	for i := range img.Pix {
		img.Pix[i] = uint8(rng.UintN(256))
	}
	var data bytes.Buffer
	if err := png.Encode(&data, img); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		telegram := &mockTelegram{replies: []mockReply{{body: photoSent}}}
		w, users := photoSendWorker(t, telegram, 101)
		w.imageTransport.data = data.Bytes()
		sendImages(w, users, []*image{{key: imagesURL + "/a.png"}}, 1)
		cached := w.imageDownloader.images[imagesURL+"/a.png"].data
		if hasSpareRoom(cached) {
			t.Errorf("the cache holds %d bytes for an image of %d", cap(cached), len(cached))
		}
	})
}

// imagesURL is where a photoSendWorker downloads images: any path under it gives an image,
// but one starting with /missing gives a 404, and one starting with /down fails the request.
const imagesURL = "http://images.test"

// imageTransport serves a photoSendWorker's downloads from memory:
// a request waiting on the network would stop a bubble's fake clock.
type imageTransport struct {
	data []byte
	hits atomic.Int32
	// freed, unless nil, holds each image until it is closed.
	freed chan struct{}
}

func (it *imageTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	it.hits.Add(1)
	switch {
	case strings.HasPrefix(r.URL.Path, "/missing"):
		return &http.Response{StatusCode: http.StatusNotFound, Body: http.NoBody}, nil
	case strings.HasPrefix(r.URL.Path, "/down"):
		return nil, errors.New("connection dropped")
	}
	if it.freed != nil {
		<-it.freed
	}
	// No length, as in a chunked response, so the read grows its buffer as it goes
	body := io.NopCloser(bytes.NewReader(it.data))
	return &http.Response{StatusCode: http.StatusOK, Body: body, ContentLength: -1}, nil
}

// hold makes the requests after it wait until free is called,
// except those for paths starting with /missing or /down.
func (it *imageTransport) hold(t *testing.T) (free func()) {
	it.freed = make(chan struct{})
	free = sync.OnceFunc(func() { close(it.freed) })
	t.Cleanup(free)
	return free
}

func TestShippedImage(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		tr   *cmdlib.Translation
		want *image
	}{
		{"a translation's image goes by its file name",
			&cmdlib.Translation{Image: "flag.png", ImageBytes: []byte("png")}, &image{key: "flag.png", data: []byte("png")}},
		{"a translation without one has none", &cmdlib.Translation{}, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := shippedImage(tc.tr)
			if (got == nil) != (tc.want == nil) {
				t.Fatalf("image = %+v, want %+v", got, tc.want)
			}
			if got != nil && (got.key != tc.want.key || !bytes.Equal(got.data, tc.want.data)) {
				t.Errorf("image = %+v, want %+v", got, tc.want)
			}
		})
	}
}

const testImageURL = "https://example.com/preview.jpg"

// cacheStart is when TestImageCache's steps count from.
var cacheStart = time.Unix(1000, 0)

// cacheStep is what the bot learns at the offset from cacheStart.
type cacheStep struct {
	at    time.Duration
	learn func(c *imageCache, now time.Time)
}

// sent learns a send's outcome.
func sent(at time.Duration, o photoOutcome) cacheStep {
	return cacheStep{at, func(c *imageCache, now time.Time) { c.learn(o, now) }}
}

// cacheView is what dispatch reads of an image.
type cacheView struct {
	id      string
	uploads bool
}

func TestImageCache(t *testing.T) {
	t.Parallel()
	const ttl = imageTTL
	site := &image{key: testImageURL}
	ad := &image{key: "flag.png", data: []byte("png")}
	uploaded := func(at time.Duration, img *image, id string) cacheStep {
		return sent(at, photoOutcome{key: img.key, uploadedID: id, downloadedAt: cacheStart.Add(at)})
	}
	timedOut := func(at time.Duration, img *image) cacheStep {
		return sent(at, photoOutcome{key: img.key, timedOut: true})
	}
	refused := func(at time.Duration, img *image) cacheStep {
		return sent(at, photoOutcome{key: img.key, rejected: true})
	}
	byID := func(id string) cacheView { return cacheView{id: id, uploads: true} }
	upload := cacheView{uploads: true}
	givenUp := cacheView{}
	// The rows look the image up for a message queued at queued, sent at at.
	tests := []struct {
		name   string
		steps  []cacheStep
		img    *image
		queued time.Duration
		at     time.Duration
		want   cacheView
	}{
		{"an upload's id sends its image",
			[]cacheStep{uploaded(0, site, "id")}, site, ttl - time.Second, ttl - time.Second, byID("id")},
		{"in a message queued in time, however late it is sent",
			[]cacheStep{uploaded(0, site, "id")}, site, ttl - time.Second, imageIDTTL - time.Second, byID("id")},
		{"a message queued an imageTTL after the download uploads afresh, though sends use the id",
			[]cacheStep{uploaded(0, site, "id"), sent(ttl/2, photoOutcome{key: site.key})}, site, ttl, ttl, upload},
		{"however late the upload",
			[]cacheStep{sent(ttl/2, photoOutcome{key: site.key, uploadedID: "id", downloadedAt: cacheStart})},
			site, ttl, ttl, upload},
		{"the bot caches an id an imageIDTTL",
			[]cacheStep{uploaded(0, site, "id")}, site, 0, imageIDTTL, upload},
		{"a refused id is dropped",
			[]cacheStep{uploaded(0, site, "id"), refused(time.Second, site)}, site, 0, 2 * time.Second, upload},
		{"an upload after a refusal replaces the id",
			[]cacheStep{uploaded(0, site, "old"), refused(time.Second, site), uploaded(time.Second, site, "new")},
			site, 0, 2 * time.Second, byID("new")},
		{"an upload timeout gives the image up",
			[]cacheStep{timedOut(0, site)}, site, 0, ttl - time.Second, givenUp},
		{"the give-up lapses an imageTTL after the timeout",
			[]cacheStep{timedOut(0, site)}, site, 0, ttl, upload},
		{"a give-up keeps the id",
			[]cacheStep{uploaded(0, site, "id"), timedOut(time.Second, site)}, site, 0, 2 * time.Second,
			cacheView{id: "id"}},
		{"a refusal keeps the give-up",
			[]cacheStep{timedOut(0, site), refused(time.Second, site)}, site, 0, 2 * time.Second, givenUp},
		{"a shipped image's id serves any message for an imageIDTTL",
			[]cacheStep{uploaded(0, ad, "id")}, ad, imageIDTTL - time.Second, imageIDTTL - time.Second, byID("id")},
		{"and then expires",
			[]cacheStep{uploaded(0, ad, "id")}, ad, 0, imageIDTTL, upload},
		{"its give-up lapses an imageTTL after the timeout",
			[]cacheStep{timedOut(0, ad)}, ad, 0, ttl, upload},
		{"a shipped image gives up too",
			[]cacheStep{timedOut(0, ad)}, ad, 0, time.Second, givenUp},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var c imageCache
			for _, s := range tc.steps {
				s.learn(&c, cacheStart.Add(s.at))
			}
			var got cacheView
			got.id, got.uploads = c.lookup(tc.img, cacheStart.Add(tc.at), cacheStart.Add(tc.queued))
			if got != tc.want {
				t.Errorf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestImageCacheSweeps(t *testing.T) {
	t.Parallel()
	t.Run("an expired id is dropped", func(t *testing.T) {
		t.Parallel()
		var c imageCache
		c.learn(photoOutcome{key: testImageURL, uploadedID: "id", downloadedAt: cacheStart}, cacheStart)
		c.learn(photoOutcome{key: "flag.png", uploadedID: "id"}, cacheStart.Add(imageIDTTL))
		if len(c.images) != 1 {
			t.Errorf("held %d images, want 1", len(c.images))
		}
	})
	t.Run("a give-up outlives a sweep", func(t *testing.T) {
		t.Parallel()
		var c imageCache
		c.learn(photoOutcome{}, cacheStart)
		c.learn(photoOutcome{key: testImageURL, timedOut: true}, cacheStart.Add(imageTTL/2))
		c.learn(photoOutcome{}, cacheStart.Add(imageTTL))
		if _, uploads := c.lookup(&image{key: testImageURL}, cacheStart.Add(imageTTL), cacheStart); uploads {
			t.Error("the image uploads before its give-up ends")
		}
	})
}

func TestAttempt(t *testing.T) {
	t.Parallel()
	site := &image{key: testImageURL}
	timeout := mockReply{err: os.ErrDeadlineExceeded}
	tests := []struct {
		name       string
		img        *image
		fileID     string
		reply      mockReply
		wantSent   string
		wantResult int
		want       photoOutcome
	}{
		{"an upload learns its id", site, "", mockReply{body: photoSent},
			"upload", messageSent, photoOutcome{imageMode: db.ImageUpload, uploadedID: "large"}},
		{"a held id sends the image", site, "known", mockReply{body: photoSent},
			"known", messageSent, photoOutcome{imageMode: db.ImageFileID}},
		{"a refused id is reported", site, "stale", mockReply{body: unknownFileID},
			"stale", messageFileIDRejected, photoOutcome{imageMode: db.ImageFileID, rejected: true}},
		{"a timed-out upload is reported", site, "", timeout,
			"upload", messageTimeout, photoOutcome{imageMode: db.ImageUpload, timedOut: true}},
		{"a send by id that times out is no upload timeout", site, "known", timeout,
			"known", messageTimeout, photoOutcome{imageMode: db.ImageFileID}},
		{"another bad request is no refusal", site, "known", mockReply{body: chatNotFound},
			"known", messageChatNotFound, photoOutcome{imageMode: db.ImageFileID}},
		{"an upload is never a refused id", site, "", mockReply{body: unknownFileID},
			"upload", messageFileIDRejected, photoOutcome{imageMode: db.ImageUpload}},
		{name: "a skipped chat uploads nothing", img: site, wantResult: messageSkipped},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			telegram := &mockTelegram{replies: []mockReply{tc.reply}}
			cfg := &botconfig.Config{}
			var wantSent []string
			if tc.wantSent == "" {
				cfg.WhitelistChats = []int64{2}
			} else {
				wantSent = []string{tc.wantSent}
			}
			w := &worker{
				cfg:  cfg,
				bots: map[string]*bot.Bot{"ep": newBotOn(t, telegram)},
			}
			p := &photoParams{
				SendPhotoParams: &bot.SendPhotoParams{ChatID: int64(1)},
				image:           tc.img,
				sentImage:       tc.img,
				fileID:          tc.fileID,
				upload:          []byte("image"),
			}
			result, _, _, got := w.attempt("ep", p)
			if result != tc.wantResult {
				t.Errorf("result = %d, want %d", result, tc.wantResult)
			}
			if !slices.Equal(telegram.sent, wantSent) {
				t.Errorf("sent %v, want %v", telegram.sent, wantSent)
			}
			tc.want.key = tc.img.key
			if got != tc.want {
				t.Errorf("outcome = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestDeferredSendableTakesAnImage(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		image     *image
		wantPhoto bool
	}{
		{"no image sends text", nil, false},
		{"an image sends a photo", &image{key: testImageURL}, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var noRender *renderParams
			msg := noRender.asDeferredSendable(&cmdlib.Translation{}, true, tc.image, nil)
			p, isPhoto := msg.(*photoParams)
			if isPhoto != tc.wantPhoto {
				t.Fatalf("photo = %t, want %t", isPhoto, tc.wantPhoto)
			}
			if isPhoto && p.image != tc.image {
				t.Error("the photo does not carry the image")
			}
		})
	}
}

// With images on, an online notification queues a photo of its image,
// with the profile image as its fallback,
// of the profile image alone where its site reported no image, or else of the placeholder.
func TestNotificationQueuesImageURL(t *testing.T) {
	t.Parallel()
	const nickname = "online_model"
	const url = "http://" + nickname + ".jpg"
	const profile = "http://" + nickname + "-profile.jpg"
	tests := []struct {
		name        string
		showImages  bool
		hideImages  bool
		url         string
		profile     string
		wantImage   string
		wantProfile string
	}{
		{"with images on it is a photo", true, false, url, profile, url, profile},
		{"with images off it is text", false, false, url, profile, "", ""},
		{"with only a profile image reported it shows that", true, false, "", profile, profile, ""},
		{"with no image reported it shows the placeholder", true, false, "", "", "image-unavailable.en.png", ""},
		{"with the streamer's images off it is text", true, true, url, profile, "", ""},
		{"with the streamer's images off and no image reported it is text", true, true, "", "", "", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newTestWorker()
			w.initCache()
			cfg := testConfig
			cfg.ShowImages = tc.showImages
			w.cfg = &cfg
			tr := testTranslations
			tr.ImageUnavailable = &cmdlib.Translation{Image: "image-unavailable.en.png", ImageBytes: []byte("placeholder")}
			w.tr["test"] = &tr
			streamer := w.mockDB.insertStreamer(db.Streamer{Nickname: nickname, UnconfirmedStatus: cmdlib.StatusOnline})
			w.unconfirmedOnlineStreamers[nickname] = cmdlib.StreamerInfo{ImageURL: tc.url, ProfileImageURL: tc.profile}
			insertSubscription(w.mockDB, "test", 1, nickname)
			w.listOnlineStreamers(testMessage(w, 1, "pics", 100))
			// The images are turned off while the notification waits in notification_queue
			streamer.hideImages = tc.hideImages
			w.enqueueNotifications(w.db.NewNotifications())
			completeDownloads(w)
			q := w.sendQueue.pop()
			if q == nil {
				t.Fatal("nothing was queued")
			}
			var image, profile string
			if p, ok := q.message.(*photoParams); ok {
				image, profile = p.image.key, p.image.fallbackURL
			}
			if image != tc.wantImage {
				t.Errorf("the photo's image = %q, want %q", image, tc.wantImage)
			}
			if profile != tc.wantProfile {
				t.Errorf("the photo's profile image = %q, want %q", profile, tc.wantProfile)
			}
		})
	}
}

// An online alert to a chat with images on is marked
// when its site reported neither an image nor a profile image, so it shows the placeholder;
// an offline alert and a chat with images off are not.
// A profile image is the image's fallback, or stands in for an image the site did not report.
func TestBuildNotificationsMarksMissingImage(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		status     cmdlib.StatusKind
		showImages bool
		url        string
		profile    string
		want       bool
		// wantProfile is the profile image the alert falls back to.
		wantProfile string
	}{
		{"an online alert with no image", cmdlib.StatusOnline, true, "", "", true, ""},
		{"one with its image", cmdlib.StatusOnline, true, "http://a.jpg", "", false, ""},
		{"one with its image and a profile image", cmdlib.StatusOnline, true, "http://a.jpg", "http://p.jpg", false,
			"http://p.jpg"},
		{"one with only a profile image", cmdlib.StatusOnline, true, "", "http://p.jpg", false, ""},
		{"one whose profile image is its image", cmdlib.StatusOnline, true, "http://a.jpg", "http://a.jpg", false, ""},
		{"one to a chat with images off", cmdlib.StatusOnline, false, "", "", false, ""},
		{"an offline alert", cmdlib.StatusOffline, true, "", "", false, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newTestWorker()
			w.initCache()
			cfg := testConfig
			cfg.OfflineNotifications = true
			w.cfg = &cfg
			id := w.mockDB.insertStreamer(db.Streamer{Nickname: "s1"}).ID
			insertSubscription(w.mockDB, "test", 100, "s1")
			w.db.SetShowImages("test", w.db.EnsureUserAndChat("test", 100), tc.showImages)
			w.unconfirmedOnlineStreamers["s1"] = cmdlib.StreamerInfo{ImageURL: tc.url, ProfileImageURL: tc.profile}
			nots := w.buildNotifications([]db.ConfirmedStatusChange{
				{StreamerID: id, Nickname: "s1", Status: tc.status, PrevStatus: cmdlib.StatusOnline},
			}, 1000)
			if len(nots) != 1 {
				t.Fatalf("%d notifications, want 1", len(nots))
			}
			if nots[0].MissingImage != tc.want {
				t.Errorf("missing image = %t, want %t", nots[0].MissingImage, tc.want)
			}
			if nots[0].ProfileImageURL != tc.wantProfile {
				t.Errorf("profile image = %q, want %q", nots[0].ProfileImageURL, tc.wantProfile)
			}
		})
	}
}

// An alert missing its image on an endpoint gone from the config is cleared, not a panic.
func TestMissingImageForUnknownEndpointIsDropped(t *testing.T) {
	t.Parallel()
	w := newTestWorker()
	w.initCache()
	cfg := testConfig
	cfg.ShowImages = true
	w.cfg = &cfg

	id := w.mockDB.insertStreamer(db.Streamer{Nickname: "s1"}).ID
	w.db.StoreNotifications([]db.Notification{{
		Endpoint:     "removed_from_config",
		UserID:       w.db.EnsureUserAndChat("removed_from_config", 1),
		StreamerID:   &id,
		Nickname:     "s1",
		Status:       cmdlib.StatusOnline,
		Kind:         db.NotificationPacket,
		MissingImage: true,
	}})
	w.enqueueNotifications(w.db.NewNotifications())

	if n := len(w.mockDB.notifications); n != 0 {
		t.Errorf("%d alerts left queued, want the alert cleared", n)
	}
}

// A batch's notifications of one URL and profile URL share an image,
// so the queue holds the URL once.
// Streamers that share an image URL keep their own profile images.
func TestBatchSharesImage(t *testing.T) {
	t.Parallel()
	const url = "http://a.jpg"
	tests := []struct {
		name string
		// profiles holds each streamer's profile image, each alerting a chat of its own.
		profiles   []string
		wantShared bool
	}{
		{"alerts of one image and profile image", []string{"http://p.jpg", "http://p.jpg"}, true},
		{"alerts of one image with profile images of their own", []string{"http://p1.jpg", "http://p2.jpg"}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newTestWorker()
			w.initCache()
			cfg := testConfig
			cfg.ShowImages = true
			w.cfg = &cfg
			for i, profile := range tc.profiles {
				nickname := "s" + strconv.Itoa(i)
				w.mockDB.insertStreamer(db.Streamer{Nickname: nickname, UnconfirmedStatus: cmdlib.StatusOnline})
				w.unconfirmedOnlineStreamers[nickname] = cmdlib.StreamerInfo{ImageURL: url, ProfileImageURL: profile}
				chatID := int64(i + 1)
				insertSubscription(w.mockDB, "test", chatID, nickname)
				w.listOnlineStreamers(testMessage(w, chatID, "pics", 100))
			}
			w.enqueueNotifications(w.db.NewNotifications())
			completeDownloads(w)
			var imgs []*image
			for w.sendQueue.Len() > 0 {
				if p, ok := w.sendQueue.pop().message.(*photoParams); ok {
					imgs = append(imgs, p.image)
				}
			}
			if len(imgs) != 2 {
				t.Fatalf("queued %d photos, want 2", len(imgs))
			}
			if shared := imgs[0] == imgs[1]; shared != tc.wantShared {
				t.Errorf("shared = %t, want %t", shared, tc.wantShared)
			}
			profiles := []string{imgs[0].fallbackURL, imgs[1].fallbackURL}
			slices.Sort(profiles)
			if !slices.Equal(profiles, tc.profiles) {
				t.Errorf("profile images = %v, want %v", profiles, tc.profiles)
			}
		})
	}
}

// A photo whose image cannot upload becomes text rendered afresh with image_unavailable set,
// whether it rendered already or carries no data.
// The photo's own caption stays as it was, for a later dispatch that sends the photo.
func TestUnavailableTextRendersAfresh(t *testing.T) {
	t.Parallel()
	tpl := texttemplate.Must(texttemplate.New("online").Parse(
		`{{ if .image_unavailable }}[unavailable] {{ end }}caption`))
	tests := []struct {
		name     string
		data     tplData
		rendered bool
	}{
		{"a photo yet to render", tplData{}, false},
		{"a rendered photo", tplData{}, true},
		{"a photo with no data", nil, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			d := &renderParams{templates: tpl, key: "online", data: tc.data}
			p := d.asDeferredPhoto(true, true, cmdlib.ParseHTML, &image{key: testImageURL})
			p.setChatID(1)
			if tc.rendered {
				p.render("")
			}
			m := p.toUnavailableText()
			m.render("")
			if m.Text != "[unavailable] caption" {
				t.Errorf("text = %q, want %q", m.Text, "[unavailable] caption")
			}
			p.render("")
			if p.Caption != "caption" {
				t.Errorf("the photo's caption = %q, want %q", p.Caption, "caption")
			}
		})
	}
}

// photoSendWorker is a test worker that sends through telegram
// and downloads through its imageTransport, with users for the chat ids.
func photoSendWorker(t *testing.T, telegram *mockTelegram, chatIDs ...int64) (*testWorker, []db.UserID) {
	w := newTestWorker()
	// Ends a send's pacing wait when the test ends, so a failing test's bubble exits
	t.Cleanup(func() { close(w.shutdownCh) })
	w.bots = map[string]*bot.Bot{"test": newBotOn(t, telegram)}
	w.imageTransport = &imageTransport{data: pngImage(t)}
	w.client = &http.Client{Transport: w.imageTransport}
	w.tpl["test"] = realTemplates("en")
	tr := testTranslations
	tr.ImageUnavailable = &cmdlib.Translation{Image: "image-unavailable.en.png", ImageBytes: []byte("placeholder")}
	w.tr["test"] = &tr
	w.sender("test").cooling = false
	users := make([]db.UserID, len(chatIDs))
	for i, chatID := range chatIDs {
		users[i], _ = w.addUserAndChat(chatID, 0, "private")
	}
	return w, users
}

// testNotificationID marks a test's message as a notification, which waits for its image.
const testNotificationID = 1

// queueImages queues an online alert of each image to its user, as text where it is nil.
func queueImages(w *testWorker, users []db.UserID, imgs []*image) {
	tr := &cmdlib.Translation{Key: "online", Parse: cmdlib.ParseHTML}
	for i, u := range users {
		w.enqueueTr(db.PriorityLow, "test", u, true, tr, tplData{}, imgs[i], nil, unprompted(db.MessagePacket),
			testNotificationID)
	}
}

// completeSends runs the worker's events until n send results complete.
func completeSends(w *testWorker, n int) {
	for done := 0; done < n; {
		select {
		case r := <-w.sendResults:
			done++
			w.completeSendResult(r)
		case u := <-w.cooledUsers:
			w.onUserCooled(u)
		case d := <-w.imageDownloader.results:
			w.completeDownload(d)
		}
	}
}

// sendImages queues an online alert of each image to its user, then completes n send results.
func sendImages(w *testWorker, users []db.UserID, imgs []*image, n int) {
	queueImages(w, users, imgs)
	completeSends(w, n)
}

// An upload's id reaches the endpoint's next send of the image, so a fan-out uploads once.
func TestFanOutUploadsOnce(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name            string
		replies         []mockReply
		results         int
		wantSent        []string
		wantDownloads   int
		wantRefusals    int
		wantUploads     int
		wantFileIDSends int
	}{
		{"the next sends name the uploaded id",
			[]mockReply{{body: photoSent}, {body: photoSent}, {body: photoSent}},
			3, []string{"upload", "large", "large"}, 1, 0, 1, 2},
		{"a refused id gives way to the next photo's upload, whose id the refused one goes by",
			[]mockReply{{body: photoSent}, {body: unknownFileID}, {body: photoSent}, {body: photoSent}},
			4, []string{"upload", "large", "upload", "large"}, 1, 1, 2, 2},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				telegram := &mockTelegram{replies: tc.replies}
				w, users := photoSendWorker(t, telegram, 101, 102, 103)
				var imgs []*image
				for range users {
					imgs = append(imgs, &image{key: imagesURL + "/preview.jpg"})
				}
				sendImages(w, users, imgs, tc.results)
				if !slices.Equal(telegram.sent, tc.wantSent) {
					t.Errorf("sent %v, want %v", telegram.sent, tc.wantSent)
				}
				for _, upload := range telegram.uploads {
					if upload != string(pngImage(t)) {
						t.Errorf("uploaded %d bytes, want the downloaded image", len(upload))
					}
				}
				if got := int(w.imageTransport.hits.Load()); got != tc.wantDownloads {
					t.Errorf("downloads = %d, want %d", got, tc.wantDownloads)
				}
				logged := count(w.mockDB.performanceLog, func(p mockPerformanceLog) bool {
					return p.kind == db.PerformanceLogImageDownload
				})
				if logged != tc.wantDownloads {
					t.Errorf("downloads logged = %d, want %d", logged, tc.wantDownloads)
				}
				refusals := count(w.mockDB.sentMessageLog, func(l mockSentMessageLog) bool {
					return l.result == messageFileIDRejected
				})
				if refusals != tc.wantRefusals {
					t.Errorf("refusals logged = %d, want %d", refusals, tc.wantRefusals)
				}
				uploads := count(w.mockDB.sentMessageLog, func(l mockSentMessageLog) bool { return l.imageMode == db.ImageUpload })
				if uploads != tc.wantUploads {
					t.Errorf("uploads logged = %d, want %d", uploads, tc.wantUploads)
				}
				fileIDSends := count(w.mockDB.sentMessageLog, func(l mockSentMessageLog) bool {
					return l.imageMode == db.ImageFileID
				})
				if fileIDSends != tc.wantFileIDSends {
					t.Errorf("sends by file id logged = %d, want %d", fileIDSends, tc.wantFileIDSends)
				}
				sent := count(w.mockDB.sentMessageLog, func(l mockSentMessageLog) bool { return l.result == messageSent })
				if sent != len(users) {
					t.Errorf("sends logged = %d, want %d", sent, len(users))
				}
			})
		})
	}
}

// A timed-out upload retries the photo after the upload postpone, unranked by a stall.
func TestTimedOutUploadPostponesBriefly(t *testing.T) {
	t.Parallel()
	// The production defaults: the private chat's postpone must outlast user_cooldown_ms.
	cfg := searchConfig(t, "123:test-token", nil)
	tests := []struct {
		name       string
		chatID     int64
		fileID     string
		want       time.Duration
		wantStalls int
	}{
		{"a private chat waits the upload postpone", 1, "", 2 * time.Second, 0},
		{"a group still waits its cooldown", -100, "", 3 * time.Second, 0},
		{"a timed-out send by id keeps the transport postpone", 1, "known", transientErrorPostpone, 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			b := newBotOn(t, &mockTelegram{replies: []mockReply{{err: os.ErrDeadlineExceeded}}})
			synctest.Test(t, func(t *testing.T) {
				w := &worker{
					cfg:         cfg,
					bots:        map[string]*bot.Bot{"ep": b},
					sendResults: make(chan msgSendResult, 16),
					cooledUsers: make(chan cooledUser, 16),
				}
				p := &photoParams{
					SendPhotoParams: &bot.SendPhotoParams{ChatID: tc.chatID},
					image:           &image{key: "flag.png", data: []byte("png")},
					sentImage:       &image{key: "flag.png", data: []byte("png")},
					fileID:          tc.fileID,
					upload:          []byte("png"),
				}
				start := time.Now()
				go w.deliver(&queuedMessage{
					userID:   1,
					endpoint: "ep",
					message:  p,
					order:    queueOrder{priority: db.PriorityLow},
					tag:      unprompted(db.NotificationPacket),
				}, p)
				r := <-w.sendResults
				if r.result != messageTimeout {
					t.Fatalf("result = %d, want a timeout", r.result)
				}
				if r.resend.message != p {
					t.Errorf("the retry sends %T, want the photo", r.resend.message)
				}
				if r.resend.stalls != tc.wantStalls {
					t.Errorf("stalls = %d, want %d", r.resend.stalls, tc.wantStalls)
				}
				<-w.cooledUsers
				if d := time.Since(start); d != tc.want {
					t.Errorf("user freed after %v, want %v", d, tc.want)
				}
			})
		})
	}
}

// An image whose upload times out turns its alerts to image-unavailable text for a while,
// the timed-out chat's included.
func TestUnsendableImageGoesAsText(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		telegram := &mockTelegram{replies: []mockReply{
			{err: os.ErrDeadlineExceeded}, {body: textSent}, {body: textSent}, {body: textSent},
		}}
		w, users := photoSendWorker(t, telegram, 101, 102, 103)
		img := &image{key: imagesURL + "/a"}
		sendImages(w, users, []*image{img, img, img}, 4)
		if want := []string{"upload", "text", "text", "text"}; !slices.Equal(telegram.sent, want) {
			t.Fatalf("sent %v, want %v", telegram.sent, want)
		}
		if got := w.imageTransport.hits.Load(); got != 1 {
			t.Errorf("downloads = %d, want 1", got)
		}
		for i, text := range telegram.texts {
			if !strings.HasPrefix(text, "[[ 🚫 image unavailable ]]\n\n🟢") {
				t.Errorf("text %d = %q, want it to open with the image-unavailable line", i, text)
			}
		}
	})
}

// A photo uploads the bytes downloaded for it, however long it waited since.
func TestDownloadedBytesUploadHoweverOld(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		telegram := &mockTelegram{replies: []mockReply{{body: photoSent}}}
		w, users := photoSendWorker(t, telegram, 101)
		p := &photoParams{
			SendPhotoParams: &bot.SendPhotoParams{},
			image:           &image{key: imagesURL + "/a.jpg"},
			downloaded:      []byte("held"),
			downloadedAt:    time.Now().Add(-2 * imageTTL),
		}
		w.enqueueMessage(db.PriorityLow, "test", p, unprompted(db.MessagePacket), users[0], 0)
		completeSends(w, 1)
		if got := w.imageTransport.hits.Load(); got != 0 {
			t.Errorf("downloads = %d, want 0", got)
		}
		if !slices.Equal(telegram.uploads, []string{"held"}) {
			t.Errorf("uploaded %q, want the held bytes", telegram.uploads)
		}
	})
}

// A photo goes by an id serving it, though its image was given up.
func TestGivenUpImageGoesByID(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		telegram := &mockTelegram{replies: []mockReply{{body: photoSent}}}
		w, users := photoSendWorker(t, telegram, 101)
		img := &image{key: testImageURL}
		s := w.sender("test")
		now := time.Now()
		s.images.learn(photoOutcome{key: img.key, uploadedID: "id", downloadedAt: now}, now)
		s.images.learn(photoOutcome{key: img.key, timedOut: true}, now)
		sendImages(w, users, []*image{img}, 1)
		if !slices.Equal(telegram.sent, []string{"id"}) {
			t.Errorf("sent %v, want the photo by its id", telegram.sent)
		}
	})
}

// A photo queued while its image's uploads are paused still takes the image's bytes,
// and uploads them once the pause lapses.
// Meanwhile it goes with the placeholder by id, never uploading it, or else as text.
func TestPausedImageStillDownloads(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name          string
		placeholderID string
		lapsed        bool
		reply         mockReply
		wantSent      string
	}{
		{"while the pause lasts", "", false, mockReply{body: textSent}, "text"},
		{"while the pause lasts, by the placeholder's id", "pid", false, mockReply{body: photoSent}, "pid"},
		{"once it lapses", "", true, mockReply{body: photoSent}, "upload"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				telegram := &mockTelegram{replies: []mockReply{tc.reply}}
				w, users := photoSendWorker(t, telegram, 101)
				s := w.sender("test")
				s.cooling = true
				img := &image{key: imagesURL + "/a.jpg"}
				s.images.learn(photoOutcome{key: img.key, timedOut: true}, time.Now())
				if tc.placeholderID != "" {
					placeholder := w.tr["test"].ImageUnavailable.Image
					s.images.learn(photoOutcome{key: placeholder, uploadedID: tc.placeholderID}, time.Now())
				}
				queueImages(w, users, []*image{img})
				w.completeDownload(<-w.imageDownloader.results)
				if tc.lapsed {
					e := s.images.images[img.key]
					e.gaveUpUntil = time.Now()
					s.images.images[img.key] = e
				}
				w.onSendDone("test")
				completeSends(w, 1)
				if !slices.Equal(telegram.sent, []string{tc.wantSent}) {
					t.Errorf("sent %v, want %s", telegram.sent, tc.wantSent)
				}
				if got := w.imageTransport.hits.Load(); got != 1 {
					t.Errorf("downloads = %d, want 1", got)
				}
			})
		})
	}
}

// A photo whose download failed still goes by an id serving it, with no placeholder logged,
// whatever became of its profile image.
func TestFailedDownloadGoesByID(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		profile string
	}{
		{"with no profile image", ""},
		{"with a profile image that fails", "/missing-p"},
		{"with a profile image that downloads", "/p.jpg"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				telegram := &mockTelegram{replies: []mockReply{{body: photoSent}}}
				w, users := photoSendWorker(t, telegram, 101)
				s := w.sender("test")
				s.cooling = true
				img := &image{key: imagesURL + "/missing"}
				if tc.profile != "" {
					img.fallbackURL = imagesURL + tc.profile
				}
				queueImages(w, users, []*image{img})
				completeDownloads(w)
				// Another chat's upload of a later download gives the bot an id.
				s.images.learn(photoOutcome{key: img.key, uploadedID: "id", downloadedAt: time.Now()}, time.Now())
				s.cooling = false
				w.trySend("test")
				completeSends(w, 1)
				if !slices.Equal(telegram.sent, []string{"id"}) {
					t.Errorf("sent %v, want the photo by its id", telegram.sent)
				}
			})
		})
	}
}

// A failed image falls back to a profile image the bot has cached an id for,
// without downloading it, within a minute of the profile image's download.
func TestFailedImageTakesProfileImageID(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		telegram := &mockTelegram{replies: []mockReply{{body: photoSent}}}
		w, users := photoSendWorker(t, telegram, 101)
		profile := imagesURL + "/p.jpg"
		w.sender("test").images.learn(
			photoOutcome{key: profile, uploadedID: "profile-id", downloadedAt: time.Now()},
			time.Now())
		sendImages(w, users, []*image{{key: imagesURL + "/missing", fallbackURL: profile}}, 1)
		if got := w.imageTransport.hits.Load(); got != 1 {
			t.Errorf("downloads = %d, want 1", got)
		}
		if !slices.Equal(telegram.sent, []string{"profile-id"}) {
			t.Errorf("sent %v, want the photo by the profile image's id", telegram.sent)
		}
	})
}

// A photo that reaches its turn with neither an id nor bytes goes with the placeholder.
func TestPhotoWithoutImageGoesWithPlaceholder(t *testing.T) {
	t.Parallel()
	expire := func(s *endpointSender, key string) {
		e := s.images.images[key]
		e.idExpires = time.Now()
		s.images.images[key] = e
	}
	tests := []struct {
		name     string
		known    photoOutcome
		atTurn   func(s *endpointSender, key string)
		replies  []mockReply
		wantSent []string
	}{
		{"its id refused", photoOutcome{uploadedID: "stale"}, nil,
			[]mockReply{{body: unknownFileID}, {body: photoSent}}, []string{"stale", "upload"}},
		{"its id expired", photoOutcome{uploadedID: "id"}, expire, []mockReply{{body: photoSent}}, []string{"upload"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				telegram := &mockTelegram{replies: tc.replies}
				w, users := photoSendWorker(t, telegram, 101)
				s := w.sender("test")
				s.cooling = true
				img := &image{key: imagesURL + "/a.jpg"}
				now := time.Now()
				o := tc.known
				o.key, o.downloadedAt = img.key, now
				s.images.learn(o, now)
				queueImages(w, users, []*image{img})
				if tc.atTurn != nil {
					tc.atTurn(s, img.key)
				}
				s.cooling = false
				w.trySend("test")
				completeSends(w, len(tc.replies))
				if !slices.Equal(telegram.sent, tc.wantSent) {
					t.Errorf("sent %v, want %v", telegram.sent, tc.wantSent)
				}
				if !slices.Equal(telegram.uploads, []string{"placeholder"}) {
					t.Errorf("uploaded %q, want the placeholder", telegram.uploads)
				}
				if got := w.imageTransport.hits.Load(); got != 0 {
					t.Errorf("downloads = %d, want 0", got)
				}
			})
		})
	}
}

// A photo whose image Telegram refuses goes again with its profile image, else the placeholder,
// and so does a later photo of the image, by the id the first one got.
// Another 400 refuses no image.
func TestRefusedUploadFallsBack(t *testing.T) {
	t.Parallel()
	refused := mockReply{body: `{"ok":false,"error_code":400,"description":"Bad Request: IMAGE_PROCESS_FAILED"}`}
	badEntities := mockReply{body: `{"ok":false,"error_code":400,"description":"Bad Request: can't parse entities"}`}
	tests := []struct {
		name    string
		profile string
		replies []mockReply
		// firstSends counts the first photo's sends, wantSent every photo's.
		// Zero queues both photos together, in one batch.
		firstSends int
		wantSent   []string
		// wantIDUnder is the image whose key takes the id "large", empty for the placeholder's.
		wantIDUnder string
	}{
		{"refused with a profile image", "/p.jpg", []mockReply{refused, {body: photoSent}, {body: photoSent}}, 2,
			[]string{"upload", "upload", "large"}, "/p.jpg"},
		{"refused with one, both queued together", "/p.jpg",
			[]mockReply{refused, {body: photoSent}, {body: photoSent}}, 0,
			[]string{"upload", "upload", "large"}, "/p.jpg"},
		{"refused without one", "", []mockReply{refused, {body: photoSent}, {body: photoSent}}, 2,
			[]string{"upload", "upload", "large"}, ""},
		{"another 400", "/p.jpg", []mockReply{badEntities, {body: photoSent}}, 1,
			[]string{"upload", "upload"}, "/a.jpg"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				telegram := &mockTelegram{replies: tc.replies}
				w, users := photoSendWorker(t, telegram, 101, 102)
				img := &image{key: imagesURL + "/a.jpg"}
				if tc.profile != "" {
					img.fallbackURL = imagesURL + tc.profile
				}
				if tc.firstSends == 0 {
					sendImages(w, users, []*image{img, img}, len(tc.replies))
				} else {
					sendImages(w, users[:1], []*image{img}, tc.firstSends)
					sendImages(w, users[1:], []*image{img}, len(tc.replies)-tc.firstSends)
				}
				if slices.Contains(telegram.uploads, "placeholder") != (tc.wantIDUnder == "") {
					t.Errorf("uploaded %d files, the placeholder among them: %t, want %t",
						len(telegram.uploads), slices.Contains(telegram.uploads, "placeholder"), tc.wantIDUnder == "")
				}
				if !slices.Equal(telegram.sent, tc.wantSent) {
					t.Errorf("sent %v, want %v", telegram.sent, tc.wantSent)
				}
				fallbacks := count(w.mockDB.performanceLog, func(p mockPerformanceLog) bool {
					return p.kind == db.PerformanceLogImageDownload && p.data["fallback_image"] == true
				})
				// A refused image's profile image downloads once, for both photos
				want := 0
				if tc.wantIDUnder == "/p.jpg" {
					want = 1
				}
				if fallbacks != want {
					t.Errorf("fallback image downloads logged = %d, want %d", fallbacks, want)
				}
				key := w.tr["test"].ImageUnavailable.Image
				if tc.wantIDUnder != "" {
					key = imagesURL + tc.wantIDUnder
				}
				now := time.Now()
				if id, _ := w.sender("test").images.lookup(&image{key: key}, now, now); id != "large" {
					t.Errorf("the id under %s = %q, want %q", key, id, "large")
				}
			})
		})
	}
}

// A photo sent back for its profile image downloads nothing else for its user:
// their photo whose download failed goes with the placeholder, without another try.
func TestSentBackPhotoRetriesNoDownload(t *testing.T) {
	t.Parallel()
	refused := mockReply{body: `{"ok":false,"error_code":400,"description":"Bad Request: IMAGE_PROCESS_FAILED"}`}
	synctest.Test(t, func(t *testing.T) {
		telegram := &mockTelegram{replies: []mockReply{refused, {body: photoSent}, {body: photoSent}, {body: photoSent}}}
		w, users := photoSendWorker(t, telegram, 101, 102)
		img := &image{key: imagesURL + "/a.jpg", fallbackURL: imagesURL + "/p.jpg"}
		s := w.sender("test")
		s.cooling = true
		queueImages(w, []db.UserID{users[0], users[1], users[1]}, []*image{img, img, {key: imagesURL + "/missing"}})
		for range 2 {
			w.completeDownload(<-w.imageDownloader.results)
		}
		s.cooling = false
		w.trySend("test")
		completeSends(w, 4)
		// The image, its profile image and the missing image, once each
		if got := w.imageTransport.hits.Load(); got != 3 {
			t.Errorf("downloads = %d, want 3", got)
		}
	})
}

// A photo sent back for its fallback image keeps its place: its user's ad waits until it is sent.
// Their reply goes meanwhile. The photo's latency counts from its first entry to the send queue.
func TestSentBackPhotoKeepsItsPlace(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		refused := mockReply{body: `{"ok":false,"error_code":400,"description":"Bad Request: IMAGE_PROCESS_FAILED"}`}
		telegram := &mockTelegram{replies: []mockReply{refused, {body: textSent}, {body: photoSent}, {body: photoSent}}}
		w, users := photoSendWorker(t, telegram, 101)
		ad := flagAd(w)
		queueImages(w, users, []*image{{key: imagesURL + "/a.jpg", fallbackURL: imagesURL + "/p.jpg"}})
		w.sendAdsTr(db.PriorityLow, "test", users[0], false, ad, "")
		completeSends(w, 1)
		tr := &cmdlib.Translation{Key: "online", Parse: cmdlib.ParseHTML}
		w.enqueueTr(db.PriorityLow, "test", users[0], false, tr, tplData{}, nil, nil, reply("list"), 0)
		// The ad would go once the user cools, unless the photo back in the download step holds it
		deadline := time.After(3 * time.Duration(testConfig.UserCooldownMs) * time.Millisecond)
		for waiting := true; waiting; {
			select {
			case u := <-w.cooledUsers:
				w.onUserCooled(u)
			case r := <-w.sendResults:
				w.completeSendResult(r)
			case <-deadline:
				waiting = false
			}
		}
		if want := []string{"upload", "text"}; !slices.Equal(telegram.sent, want) {
			t.Fatalf("sent %v while the photo was back in the download step, want %v", telegram.sent, want)
		}
		completeSends(w, 2)
		if n := len(telegram.uploads); n != 3 || telegram.uploads[n-1] != "flag" {
			t.Errorf("uploaded %d files, want the image, the profile image, then the ad", n)
		}
		sent := slices.IndexFunc(w.mockDB.sentMessageLog, func(l mockSentMessageLog) bool {
			return l.kind == db.MessagePacket && l.result == messageSent
		})
		if sent < 0 {
			t.Fatal("no photo was logged as sent")
		}
		latency := w.mockDB.sentMessageLog[sent].latency
		if want := 3*testConfig.UserCooldownMs + int(endpointCooldown.Milliseconds()); latency != want {
			t.Errorf("the photo's latency = %d ms, want %d", latency, want)
		}
	})
}

// flagAd gives the test worker a flag ad and returns its translation.
func flagAd(w *testWorker) *cmdlib.Translation {
	ads := texttemplate.New("")
	texttemplate.Must(ads.New("flag").Parse("Stop the war"))
	w.tplAds = map[string]*texttemplate.Template{"test": ads}
	return &cmdlib.Translation{Key: "flag", Parse: cmdlib.ParseRaw, Image: "flag.png", ImageBytes: []byte("flag")}
}

// An ad is dropped wherever its photo would go as text, and the message behind it still goes.
// One dropped before its send is logged as dropped.
func TestAdGoesWithItsImageOrNotAtAll(t *testing.T) {
	t.Parallel()
	noPhotoRights := mockReply{
		body: `{"ok":false,"error_code":400,"description":"Bad Request: not enough rights to send photos in the chat"}`,
	}
	tests := []struct {
		name        string
		givenUp     bool
		replies     []mockReply
		wantSent    []string
		wantDropped int
	}{
		{"its upload times out, and so the next ad of the image", false,
			[]mockReply{{err: os.ErrDeadlineExceeded}, {body: textSent}}, []string{"upload", "text"}, 1},
		{"its chat takes no photos", false,
			[]mockReply{noPhotoRights, {body: photoSent}, {body: textSent}}, []string{"upload", "upload", "text"}, 0},
		{"its image is given up", true, []mockReply{{body: textSent}}, []string{"text"}, 2},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				telegram := &mockTelegram{replies: tc.replies}
				w, users := photoSendWorker(t, telegram, 101, 102, 103)
				tr := flagAd(w)
				s := w.sender("test")
				if tc.givenUp {
					s.images.learn(photoOutcome{key: tr.Image, timedOut: true}, time.Now())
				}
				// The placeholder has an id, which an ad never takes.
				s.images.learn(photoOutcome{key: w.tr["test"].ImageUnavailable.Image, uploadedID: "pid"}, time.Now())
				// Two ads and a text queue while a send is in flight, so a dropped ad has messages behind it.
				s.cooling = true
				for _, u := range users[:2] {
					w.sendAdsTr(db.PriorityLow, "test", u, false, tr, "")
				}
				text := textMessage("next", true, true, cmdlib.ParseRaw)
				w.enqueueMessage(db.PriorityLow, "test", text, unprompted(db.MessagePacket), users[2], 0)
				w.onSendDone("test")
				completeSends(w, len(tc.replies))
				if !slices.Equal(telegram.sent, tc.wantSent) {
					t.Errorf("sent %v, want %v", telegram.sent, tc.wantSent)
				}
				if n := s.queue.Len(); n != 0 || s.cooling {
					t.Errorf("%d messages left to send and one in flight = %t, want none", n, s.cooling)
				}
				dropped := count(w.mockDB.sentMessageLog, func(l mockSentMessageLog) bool { return l.result == messageAdDropped })
				if dropped != tc.wantDropped {
					t.Errorf("logged %d ads dropped before sending, want %d", dropped, tc.wantDropped)
				}
			})
		})
	}
}

// A dropped ad is logged under its user's live id, with the time it waited in the send queue.
func TestDroppedAdLogsLiveUserAndWait(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		w, users := photoSendWorker(t, &mockTelegram{}, 101)
		tr := flagAd(w)
		s := w.sender("test")
		s.images.learn(photoOutcome{key: tr.Image, timedOut: true}, time.Now())
		s.cooling = true
		w.sendAdsTr(db.PriorityLow, "test", users[0], false, tr, "")
		// The ad's user merges into another while the ad waits.
		live := w.db.EnsureUserAndChat("other", 201)
		w.db.MigrateChat(101, 201)
		const wait = 50 * time.Millisecond
		time.Sleep(wait)
		w.onSendDone("test")
		dropped := w.mockDB.sentMessageLog[slices.IndexFunc(w.mockDB.sentMessageLog, func(l mockSentMessageLog) bool {
			return l.result == messageAdDropped
		})]
		if dropped.userID != live {
			t.Errorf("logged under user %d, want the live %d", dropped.userID, live)
		}
		if dropped.latency < int(wait.Milliseconds()) {
			t.Errorf("latency = %d ms, want at least %d", dropped.latency, wait.Milliseconds())
		}
	})
}

// An image that fails to download gives way to the placeholder,
// whether its host answers without it or not at all.
func TestUnreachableImageShowsPlaceholder(t *testing.T) {
	t.Parallel()
	tooMany := mockReply{
		body: `{"ok":false,"error_code":429,"description":"Too Many Requests","parameters":{"retry_after":1}}`,
	}
	sent := mockReply{body: photoSent}
	tests := []struct {
		name     string
		path     string
		chats    int
		replies  []mockReply
		wantSent []string
	}{
		{"a missing image", "/missing", 2, []mockReply{sent, sent}, []string{"upload", "large"}},
		{"an image its host fails to answer", "/down", 2, []mockReply{sent, sent}, []string{"upload", "large"}},
		{"a placeholder alert sent again after a 429", "/missing", 2,
			[]mockReply{tooMany, sent, sent}, []string{"upload", "upload", "large"}},
		{"and uploaded again", "/missing", 1, []mockReply{tooMany, sent}, []string{"upload", "upload"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				telegram := &mockTelegram{replies: tc.replies}
				w, users := photoSendWorker(t, telegram, []int64{101, 102}[:tc.chats]...)
				img := &image{key: imagesURL + tc.path}
				sendImages(w, users, slices.Repeat([]*image{img}, tc.chats), len(tc.replies))
				if !slices.Equal(telegram.sent, tc.wantSent) {
					t.Errorf("sent %v, want %v", telegram.sent, tc.wantSent)
				}
				for _, upload := range telegram.uploads {
					if upload != "placeholder" {
						t.Errorf("uploaded %q, want the placeholder", upload)
					}
				}
				if got := w.imageTransport.hits.Load(); got != 1 {
					t.Errorf("downloads = %d, want 1", got)
				}
				now := time.Now()
				s := w.sender("test")
				if id, _ := s.images.lookup(img, now, now); id != "" {
					t.Errorf("the image's URL got the id %q, want none", id)
				}
				if id, _ := s.images.lookup(shippedImage(w.tr["test"].ImageUnavailable), now, now); id != "large" {
					t.Errorf("the placeholder's id = %q, want %q", id, "large")
				}
			})
		})
	}
}

// A failed image gives way to its profile image, which takes the file id, then to the placeholder.
func TestFailedImageFallsBackToProfileImage(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		image   string
		profile string
		// want is the image the photo goes with, empty for the placeholder.
		want          string
		wantDownloads int32
	}{
		{"an image that downloads", "/a.jpg", "/p.jpg", "/a.jpg", 1},
		{"a failed image takes its profile image", "/missing", "/p.jpg", "/p.jpg", 2},
		{"a failed profile image gives way to the placeholder", "/missing", "/missing-p", "", 2},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				telegram := &mockTelegram{replies: []mockReply{{body: photoSent}}}
				w, users := photoSendWorker(t, telegram, 101)
				sendImages(w, users, []*image{{key: imagesURL + tc.image, fallbackURL: imagesURL + tc.profile}}, 1)
				if got := w.imageTransport.hits.Load(); got != tc.wantDownloads {
					t.Errorf("downloads = %d, want %d", got, tc.wantDownloads)
				}
				// Every download after the image's is its profile image's.
				fallbacks := count(w.mockDB.performanceLog, func(p mockPerformanceLog) bool {
					return p.kind == db.PerformanceLogImageDownload && p.data["fallback_image"] == true
				})
				if want := int(tc.wantDownloads) - 1; fallbacks != want {
					t.Errorf("fallback image downloads logged = %d, want %d", fallbacks, want)
				}
				if placeholder := slices.Equal(telegram.uploads, []string{"placeholder"}); placeholder != (tc.want == "") {
					t.Errorf("uploaded %q, want the placeholder: %t", telegram.uploads, tc.want == "")
				}
				now := time.Now()
				for _, path := range []string{tc.image, tc.profile} {
					var wantID string
					if path == tc.want {
						wantID = "large"
					}
					if id, _ := w.sender("test").images.lookup(&image{key: imagesURL + path}, now, now); id != wantID {
						t.Errorf("the id of %s = %q, want %q", path, id, wantID)
					}
				}
			})
		})
	}
}

// A failed download goes as text when the translations ship no placeholder.
func TestFailedDownloadWithoutPlaceholderGoesAsText(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		telegram := &mockTelegram{replies: []mockReply{{body: textSent}}}
		w, users := photoSendWorker(t, telegram, 101)
		w.tr["test"].ImageUnavailable = &cmdlib.Translation{}
		sendImages(w, users, []*image{{key: imagesURL + "/missing"}}, 1)
		if !slices.Equal(telegram.sent, []string{"text"}) {
			t.Errorf("sent %v, want text", telegram.sent)
		}
	})
}

// Each dispatch chooses what a photo goes as, so a resend goes by an id the bot learned meanwhile,
// whether the first send carried the placeholder or went as text.
func TestResendGoesByALaterID(t *testing.T) {
	t.Parallel()
	tooMany := mockReply{
		body: `{"ok":false,"error_code":429,"description":"Too Many Requests","parameters":{"retry_after":1}}`,
	}
	// The resend after the placeholder is refused, so the refusal must drop the image's id,
	// and the next send uploads the placeholder again.
	tests := []struct {
		name     string
		path     string
		gaveUp   bool
		replies  []mockReply
		wantSent []string
	}{
		{"after the placeholder", "/missing", false,
			[]mockReply{tooMany, {body: unknownFileID}, {body: photoSent}}, []string{"upload", "id", "upload"}},
		{"after the text", "/a.jpg", true, []mockReply{tooMany, {body: photoSent}}, []string{"text", "id"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				telegram := &mockTelegram{replies: tc.replies}
				w, users := photoSendWorker(t, telegram, 101)
				s := w.sender("test")
				img := &image{key: imagesURL + tc.path}
				if tc.gaveUp {
					s.images.learn(photoOutcome{key: img.key, timedOut: true}, time.Now())
				}
				queueImages(w, users, []*image{img})
				completeSends(w, 1)
				now := time.Now()
				s.images.learn(photoOutcome{key: img.key, uploadedID: "id", downloadedAt: now}, now)
				completeSends(w, len(tc.replies)-1)
				if !slices.Equal(telegram.sent, tc.wantSent) {
					t.Errorf("sent %v, want %v", telegram.sent, tc.wantSent)
				}
			})
		})
	}
}
