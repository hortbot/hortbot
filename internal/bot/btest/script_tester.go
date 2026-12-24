// Package btest implements a script test system for the bot package.
package btest

import (
	"bufio"
	"context"
	"encoding/json/v2"
	"math/rand"
	"os"
	"reflect"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
	"unicode"

	"github.com/hortbot/hortbot/internal/bot"
	"github.com/hortbot/hortbot/internal/bot/botmocks"
	"github.com/hortbot/hortbot/internal/db/botstate"
	"github.com/hortbot/hortbot/internal/db/dbsql"
	"github.com/hortbot/hortbot/internal/pkg/apiclient/extralife/extralifemocks"
	"github.com/hortbot/hortbot/internal/pkg/apiclient/hltb/hltbmocks"
	"github.com/hortbot/hortbot/internal/pkg/apiclient/lastfm/lastfmmocks"
	"github.com/hortbot/hortbot/internal/pkg/apiclient/simple/simplemocks"
	"github.com/hortbot/hortbot/internal/pkg/apiclient/steam/steammocks"
	"github.com/hortbot/hortbot/internal/pkg/apiclient/tinyurl/tinyurlmocks"
	"github.com/hortbot/hortbot/internal/pkg/apiclient/twitch/twitchmocks"
	"github.com/hortbot/hortbot/internal/pkg/apiclient/urban/urbanmocks"
	"github.com/hortbot/hortbot/internal/pkg/apiclient/xkcd/xkcdmocks"
	"github.com/hortbot/hortbot/internal/pkg/apiclient/youtube/youtubemocks"
	testpgpool "github.com/hortbot/hortbot/internal/pkg/testpostgres/pgpool"
	"github.com/hortbot/hortbot/internal/pkg/testutil"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zikaeroh/ctxlog"
	"golang.org/x/oauth2"
	"gotest.tools/v3/assert"
)

// RunScript runs the a single script test.
func RunScript(t *testing.T, filename string, freshDB func(t testing.TB) *pgxpool.Pool) {
	db := freshDB(t)
	// db.Close() must happen inside the synctest bubble (pgx creates timers
	// that need to be drained while fake time is still active), but we keep
	// a fallback here in case the bubble never runs.
	dbClosed := false
	defer func() {
		if !dbClosed {
			db.Close()
		}
	}()

	// Capture the real wall-clock time before entering the synctest bubble.
	realNow := time.Now()

	synctest.Test(t, func(t *testing.T) {
		defer func() { db.Close(); dbClosed = true }()

		st := scriptTester{
			filename: filename,
			db:       db,
			queries:  dbsql.New(db),
			realNow:  realNow,
		}

		st.test(t)
	})
}

const (
	countSend                  = "send"
	countNotifyEventsubUpdates = "notify_eventsub_updates"
)

type scriptTester struct {
	filename string

	db                     *pgxpool.Pool
	queries                *dbsql.Queries
	realNow                time.Time
	sender                 *SenderMock
	eventsubUpdateNotifier *botmocks.EventsubUpdateNotifierMock

	lastFM    *lastfmmocks.APIMock
	youtube   *youtubemocks.APIMock
	xkcd      *xkcdmocks.APIMock
	extraLife *extralifemocks.APIMock
	twitch    *twitchmocks.APIMock
	steam     *steammocks.APIMock
	tinyURL   *tinyurlmocks.APIMock
	urban     *urbanmocks.APIMock
	simple    *simplemocks.APIMock
	hltb      *hltbmocks.APIMock

	bc bot.Config
	b  *bot.Bot

	stateRandSeed    int
	stateRandSeedSet bool

	counts     map[string]int
	idToNameMu sync.RWMutex
	idToName   map[int64]string
	mockFuncs  map[any]*atomic.Value

	ctx         context.Context
	currLine    string
	currLineNum int
	actions     []action

	sentBefore int
	needNoSend bool

	notifyEventsubUpdatesCallsBefore int
	needNoNotifyEventsubUpdatesCalls bool
	needPanic                        bool
}

type action struct {
	number int
	line   string
	fn     func(context.Context)
}

func (st *scriptTester) addAction(fn func(context.Context)) {
	st.actions = append(st.actions, action{
		number: st.currLineNum,
		line:   st.currLine,
		fn:     fn,
	})
}

func (st *scriptTester) setIDToName(id int64, name string) {
	st.idToNameMu.Lock()
	st.idToName[id] = name
	st.idToNameMu.Unlock()
}

func (st *scriptTester) getIDToName(id int64) string {
	st.idToNameMu.RLock()
	name := st.idToName[id]
	st.idToNameMu.RUnlock()
	return name
}

func bindMockFunc[F any](st *scriptTester, dst *F) func(F) {
	slot, ok := st.mockFuncs[dst]
	if !ok {
		slot = &atomic.Value{}
		st.mockFuncs[dst] = slot
		dstVal := reflect.ValueOf(dst).Elem()
		dstVal.Set(reflect.MakeFunc(dstVal.Type(), func(args []reflect.Value) []reflect.Value {
			v := slot.Load()
			if v == nil {
				panic("mock method called before being configured")
			}
			return v.(reflect.Value).Call(args)
		}))
	}

	return func(fn F) {
		slot.Store(reflect.ValueOf(fn))
	}
}

func setMockFunc[F any](st *scriptTester, dst *F, fn F) {
	setter := bindMockFunc(st, dst)
	st.addAction(func(_ context.Context) {
		setter(fn)
	})
}

func (st *scriptTester) ensureBot(ctx context.Context, t testing.TB) {
	if st.b == nil {
		var stateOpts []botstate.Option
		if st.stateRandSeedSet {
			rng := rand.New(rand.NewSource(int64(st.stateRandSeed))) //nolint:gosec
			stateOpts = append(stateOpts, botstate.WithRand(intnAdapter{rng}))
		}
		stateOpts = append(stateOpts, botstate.WithNow(time.Now))
		st.bc.State = botstate.New(stateOpts...)

		st.b = bot.New(&st.bc)
		assert.NilError(t, st.b.Init(ctx))
	}
}

type intnAdapter struct{ *rand.Rand }

func (r intnAdapter) IntN(n int) int { return r.Intn(n) }

func (st *scriptTester) test(t testing.TB) {
	defer func() {
		if r := recover(); r != nil {
			t.Errorf("panic: %v", r)
			t.Logf("%s", debug.Stack())
			t.FailNow()
		}
	}()

	st.counts = make(map[string]int)
	st.idToName = make(map[int64]string)
	st.mockFuncs = make(map[any]*atomic.Value)
	st.sender = &SenderMock{
		SendMessageFunc: func(ctx context.Context, origin, target, message string) error { return nil },
	}
	st.eventsubUpdateNotifier = &botmocks.EventsubUpdateNotifierMock{
		NotifyEventsubUpdatesFunc: func(ctx context.Context, queries *dbsql.Queries) error { return nil },
	}
	st.lastFM = &lastfmmocks.APIMock{}
	st.youtube = &youtubemocks.APIMock{}
	st.xkcd = &xkcdmocks.APIMock{}
	st.extraLife = &extralifemocks.APIMock{}
	st.twitch = &twitchmocks.APIMock{
		SendChatMessageFunc: func(ctx context.Context, broadcasterID, modID int64, modToken *oauth2.Token, message string) (*oauth2.Token, error) {
			if modID == 0 {
				panic("modID is 0")
			}

			// Backwards compat hack; make chat message API pretend to be the old API.
			origin := st.getIDToName(modID)
			if origin == "" {
				origin = "@" + strconv.FormatInt(modID, 10)
			}
			target := "#" + st.getIDToName(broadcasterID)
			if target == "#" {
				target = "@" + strconv.FormatInt(broadcasterID, 10)
			}
			return nil, st.sender.SendMessage(ctx, origin, target, message)
		},
	}
	st.steam = &steammocks.APIMock{}
	st.tinyURL = &tinyurlmocks.APIMock{}
	st.urban = &urbanmocks.APIMock{}
	st.simple = &simplemocks.APIMock{}
	st.hltb = &hltbmocks.APIMock{}

	logger, stop := testutil.Logger(t)
	t.Cleanup(stop)
	st.ctx = ctxlog.WithLogger(t.Context(), logger)

	st.bc = bot.Config{
		DB:                     st.db,
		EventsubUpdateNotifier: st.eventsubUpdateNotifier,
		LastFM:                 st.lastFM,
		YouTube:                st.youtube,
		XKCD:                   st.xkcd,
		ExtraLife:              st.extraLife,
		Twitch:                 st.twitch,
		Steam:                  st.steam,
		TinyURL:                st.tinyURL,
		Urban:                  st.urban,
		Simple:                 st.simple,
		HLTB:                   st.hltb,
		PublicJoin:             true,
	}

	f, err := os.Open(st.filename)
	assert.NilError(t, err)
	defer f.Close()

	scanner := bufio.NewScanner(f)
	lineNum := 0

	for scanner.Scan() {
		lineNum++

		line := scanner.Text()
		line = strings.TrimLeftFunc(line, unicode.IsSpace)
		st.currLine = line
		st.currLineNum = lineNum

		if line == "" || line[0] == '#' {
			continue
		}

		var directive string
		var args string

		i := strings.IndexByte(line, ' ')
		if i > 0 {
			directive = line[:i]
			args = strings.TrimLeftFunc(line[i+1:], unicode.IsSpace)
		} else {
			directive = line
		}

		fn := directiveFuncs[directive]
		if fn == nil {
			t.Fatalf("line %d: unknown directive %s", lineNum, directive)
		}

		fn(st, t, directive, args, lineNum)
	}

	assert.NilError(t, scanner.Err())

	if len(st.actions) == 0 {
		t.Error("no actions were provided")
		t.FailNow()
	}

	defer func() {
		if st.b != nil {
			st.b.Stop() // Inside its on func, as st.b is set inside an action.
		}
	}()

	for _, action := range st.actions {
		func() {
			defer func() {
				if r := recover(); r != nil {
					if st.needPanic {
						st.needPanic = false
						return
					}

					panic(r)
				}
			}()

			t.Logf("line %d: %s", action.number, action.line)
			action.fn(st.ctx)
			synctest.Wait()
		}()
	}

	assert.Equal(t, len(st.sender.SendMessageCalls()), st.counts[countSend])
	assert.Equal(t, len(st.eventsubUpdateNotifier.NotifyEventsubUpdatesCalls()), st.counts[countNotifyEventsubUpdates])
}

func (st *scriptTester) skip(t testing.TB, _, reason string, lineNum int) {
	if reason == "" {
		t.Skipf("line %d", lineNum)
	} else {
		t.Skipf("line %d: %s", lineNum, reason)
	}
}

func (st *scriptTester) pgxDebug(t testing.TB, _, _ string, _ int) {
	st.addAction(func(_ context.Context) {
		st.ctx = testpgpool.WithDebug(st.ctx, t) //nolint:fatcontext
	})
}

func (st *scriptTester) botConfig(t testing.TB, _, args string, lineNum int) {
	assert.Assert(t, st.b == nil, "bot has already been created, cannot configure")

	var bcj struct {
		*bot.Config

		Rand *int
	}

	bcj.Config = &st.bc

	assert.NilError(t, json.Unmarshal([]byte(args), &bcj), "line %d", lineNum)

	if bcj.Rand != nil {
		rng := rand.New(rand.NewSource(int64(*bcj.Rand))) //nolint:gosec

		fakeRand := &botmocks.RandMock{}
		fakeRand.IntnFunc = rng.Intn
		fakeRand.Float64Func = rng.Float64

		st.bc.Rand = fakeRand

		st.stateRandSeed = *bcj.Rand
		st.stateRandSeedSet = true
	}
}

func (st *scriptTester) checkpoint(_ testing.TB, _, _ string, _ int) {
	st.addAction(func(ctx context.Context) {
		st.doCheckpoint()
	})
}

func (st *scriptTester) doCheckpoint() {
	st.sentBefore = len(st.sender.SendMessageCalls())
	st.notifyEventsubUpdatesCallsBefore = len(st.eventsubUpdateNotifier.NotifyEventsubUpdatesCalls())
}

func (st *scriptTester) dumpState(t testing.TB, _, _ string, lineNum int) {
	st.addAction(func(ctx context.Context) {
		dump, err := st.bc.State.Dump(ctx, st.queries)
		if err != nil {
			t.Logf("line %d: dump state: %v", lineNum, err)
			return
		}
		t.Logf("line %d:\n%s", lineNum, dump)
	})
}

func (st *scriptTester) shouldPanic(t testing.TB, _ string, _ string, lineNum int) {
	st.addAction(func(ctx context.Context) {
		st.needPanic = true
	})
}

var directiveFuncs = map[string]func(st *scriptTester, t testing.TB, directive, args string, lineNum int){
	"skip":                          (*scriptTester).skip,
	"pgx_debug":                     (*scriptTester).pgxDebug,
	"bot_config":                    (*scriptTester).botConfig,
	"dump_state":                    (*scriptTester).dumpState,
	"insert_channel":                (*scriptTester).insertChannel,
	"insert_custom_command":         (*scriptTester).insertCustomCommand,
	"insert_repeated_command":       (*scriptTester).insertRepeatedCommand,
	"insert_scheduled_command":      (*scriptTester).insertScheduledCommand,
	"insert_command_info":           (*scriptTester).insertCommandInfo,
	"upsert_twitch_token":           (*scriptTester).upsertTwitchToken,
	"delete_twitch_token":           (*scriptTester).deleteTwitchToken,
	"checkpoint":                    (*scriptTester).checkpoint,
	"handle":                        (*scriptTester).handle,
	"handle_me":                     (*scriptTester).handle,
	"send":                          (*scriptTester).send,
	"send_match":                    (*scriptTester).sendMatch,
	"send_any":                      (*scriptTester).sendAny,
	"no_send":                       (*scriptTester).noSend,
	"notify_eventsub_updates":       (*scriptTester).notifyEventsubUpdatesCalls,
	"no_notify_eventsub_updates":    (*scriptTester).noNotifyEventsubUpdatesCalls,
	"clock_forward":                 (*scriptTester).clockForward,
	"clock_set":                     (*scriptTester).clockSet,
	"sleep":                         (*scriptTester).sleep,
	"join":                          (*scriptTester).join,
	"should_panic":                  (*scriptTester).shouldPanic,
	"no_lastfm":                     (*scriptTester).noLastFM,
	"lastfm_recent_tracks":          (*scriptTester).lastFMRecentTracks,
	"no_youtube":                    (*scriptTester).noYouTube,
	"youtube_video_titles":          (*scriptTester).youtubeVideoTitles,
	"no_xkcd":                       (*scriptTester).noXKCD,
	"xkcd_comics":                   (*scriptTester).xkcdComics,
	"no_extra_life":                 (*scriptTester).noExtraLife,
	"extra_life_amounts":            (*scriptTester).extraLifeAmounts,
	"twitch_get_channel_by_id":      (*scriptTester).twitchGetChannelByID,
	"twitch_get_user_by_username":   (*scriptTester).twitchGetUserByUsername,
	"no_steam":                      (*scriptTester).noSteam,
	"steam_get_player_summary":      (*scriptTester).steamGetPlayerSummary,
	"steam_get_owned_games":         (*scriptTester).steamGetOwnedGames,
	"no_tiny_url":                   (*scriptTester).noTinyURL,
	"tiny_url_shorten":              (*scriptTester).tinyURLShorten,
	"no_urban":                      (*scriptTester).noUrban,
	"urban_define":                  (*scriptTester).urbanDefine,
	"simple_plaintext":              (*scriptTester).simplePlaintext,
	"hltb_search":                   (*scriptTester).hltbSearch,
	"twitch_modify_channel":         (*scriptTester).twitchModifyChannel,
	"twitch_get_game_by_name":       (*scriptTester).twitchGetGameByName,
	"twitch_get_game_by_id":         (*scriptTester).twitchGetGameByID,
	"twitch_search_categories":      (*scriptTester).twitchSearchCategories,
	"twitch_get_stream_by_user_id":  (*scriptTester).twitchGetStreamByUserID,
	"twitch_get_stream_by_username": (*scriptTester).twitchGetStreamByUsername,
	"twitch_get_game_links":         (*scriptTester).twitchGetGameLinks,
	"twitch_ban":                    (*scriptTester).twitchBan,
	"twitch_unban":                  (*scriptTester).twitchUnban,
	"twitch_update_chat_settings":   (*scriptTester).twitchUpdateChatSettings,
	"twitch_set_chat_color":         (*scriptTester).twitchSetChatColor,
	"twitch_delete_chat_message":    (*scriptTester).twitchDeleteChatMessage,
	"twitch_clear_chat":             (*scriptTester).twitchClearChat,
	"twitch_announce":               (*scriptTester).twitchAnnounce,
}
