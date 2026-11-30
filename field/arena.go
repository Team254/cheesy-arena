// Copyright 2014 Team 254. All Rights Reserved.
// Author: pat@patfairbank.com (Patrick Fairbank)
//
// Functions for controlling the arena and match play.

package field

import (
	"fmt"
	"github.com/Team254/cheesy-arena/game"
	"github.com/Team254/cheesy-arena/led"
	"github.com/Team254/cheesy-arena/model"
	"github.com/Team254/cheesy-arena/network"
	"github.com/Team254/cheesy-arena/partner"
	"github.com/Team254/cheesy-arena/playoff"
	"github.com/Team254/cheesy-arena/plc"
	"log"
	"math"
	"math/rand"
	"net"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	arenaLoopPeriodMs        = 10
	arenaLoopWarningMs       = 5
	dsPacketPeriodMs         = 500
	dsPacketWarningMs        = 550
	teamLogPeriodMs          = 500
	periodicTaskPeriodSec    = 15
	matchEndScoreDwellSec    = 3
	postTimeoutSec           = 4
	preLoadNextMatchDelaySec = 5
	scheduledBreakDelaySec   = 5
	earlyLateThresholdMin    = 2.5
	MaxMatchGapMin           = 20
)

// Progression of match states.
type MatchState int

const (
	PreMatch MatchState = iota
	StartMatch
	AutoPeriod
	PausePeriod
	TeleopPeriod
	PostMatch
	TimeoutActive
	PostTimeout
)

type Arena struct {
	Database         *model.Database
	EventSettings    *model.EventSettings
	accessPoint      network.AccessPoint
	networkSwitch    *network.Switch
	redSCC           *network.SCCSwitch
	blueSCC          *network.SCCSwitch
	Plc              plc.Plc
	TbaClient        *partner.TbaClient
	NexusClient      *partner.NexusClient
	BlackmagicClient *partner.BlackmagicClient
	CompanionClient  *partner.CompanionClient
	AllianceStations map[string]*AllianceStation
	Displays         map[string]*Display
	displayRevision  uint64
	TeamSigns        *TeamSigns
	Leds             *led.Controller
	ScoringPanelRegistry
	ArenaNotifiers
	MatchState
	lastMatchState                    MatchState
	CurrentMatch                      *model.Match
	MatchStartTime                    time.Time
	LastMatchTimeSec                  float64
	RedRealtimeScore                  *RealtimeScore
	BlueRealtimeScore                 *RealtimeScore
	lastDsPacketTime                  time.Time
	lastTeamLogTime                   time.Time
	lastPeriodicTaskTime              time.Time
	EventStatus                       EventStatus
	FieldVolunteers                   bool
	FieldReset                        bool
	AudienceDisplayMode               string
	SavedMatch                        *model.Match
	SavedMatchResult                  *model.MatchResult
	SavedRankings                     game.Rankings
	AllianceStationDisplayMode        string
	AllianceSelectionAlliances        []model.Alliance
	AllianceSelectionRankedTeams      []model.AllianceSelectionRankedTeam
	AllianceSelectionShowTimer        bool
	AllianceSelectionTimeRemainingSec int
	PlayoffTournament                 *playoff.PlayoffTournament
	LowerThird                        *model.LowerThird
	ShowLowerThird                    bool
	MuteMatchSounds                   bool
	matchAborted                      bool
	matchStopTime                     time.Time
	soundsPlayed                      map[*game.MatchSound]struct{}
	breakDescription                  string
	breakNextMatchName                string
	preloadedTeams                    *[6]*model.Team
	NextFoulId                        int
	DriverStationUdpSocket            *net.UDPConn
	redWonAuto                        bool
	stopMutex                         sync.Mutex
}

type AllianceStation struct {
	DsConn               *DriverStationConnection
	TeamMatchLog         *TeamMatchLog
	Ethernet             bool
	AStop                bool
	EStop                bool
	Bypass               bool
	Team                 *model.Team
	WifiStatus           network.TeamWifiStatus
	aStopReset           bool
	physicalAStop        bool
	PreMatchAStop        bool
	GameData             string
	TeamMismatch         bool
	MoveToStation        string
	lastTeamMismatchTime time.Time
}

// Creates the arena and sets it to its initial state.
func NewArena(dbPath string) (*Arena, error) {
	arena := new(Arena)
	arena.configureNotifiers()
	arena.Plc = new(plc.ModbusPlc)

	arena.AllianceStations = make(map[string]*AllianceStation)
	arena.AllianceStations["R1"] = new(AllianceStation)
	arena.AllianceStations["R2"] = new(AllianceStation)
	arena.AllianceStations["R3"] = new(AllianceStation)
	arena.AllianceStations["B1"] = new(AllianceStation)
	arena.AllianceStations["B2"] = new(AllianceStation)
	arena.AllianceStations["B3"] = new(AllianceStation)

	arena.Displays = make(map[string]*Display)

	arena.TeamSigns = NewTeamSigns()
	arena.Leds = led.NewController()

	var err error
	arena.Database, err = model.OpenDatabase(dbPath)
	if err != nil {
		return nil, err
	}
	err = arena.LoadSettings()
	if err != nil {
		return nil, err
	}

	arena.ScoringPanelRegistry.initialize()

	// Load empty match as current.
	arena.MatchState = PreMatch
	arena.LoadTestMatch()
	arena.LastMatchTimeSec = 0
	arena.lastMatchState = -1

	// Initialize display parameters.
	arena.AudienceDisplayMode = "blank"
	arena.SavedMatch = &model.Match{}
	arena.SavedMatchResult = model.NewMatchResult()
	arena.AllianceStationDisplayMode = "match"

	return arena, nil
}

// Loads or reloads the event settings upon initial setup or change.
func (arena *Arena) LoadSettings() error {
	settings, err := arena.Database.GetEventSettings()
	if err != nil {
		return err
	}
	arena.EventSettings = settings

	// Initialize the components that depend on settings.
	arena.TeamSigns.Red1.SetId(settings.TeamSignRed1Id)
	arena.TeamSigns.Red2.SetId(settings.TeamSignRed2Id)
	arena.TeamSigns.Red3.SetId(settings.TeamSignRed3Id)
	arena.TeamSigns.RedTimer.SetId(settings.TeamSignRedTimerId)
	arena.TeamSigns.Blue1.SetId(settings.TeamSignBlue1Id)
	arena.TeamSigns.Blue2.SetId(settings.TeamSignBlue2Id)
	arena.TeamSigns.Blue3.SetId(settings.TeamSignBlue3Id)
	arena.TeamSigns.BlueTimer.SetId(settings.TeamSignBlueTimerId)
	accessPointWifiStatuses := [6]*network.TeamWifiStatus{
		&arena.AllianceStations["R1"].WifiStatus,
		&arena.AllianceStations["R2"].WifiStatus,
		&arena.AllianceStations["R3"].WifiStatus,
		&arena.AllianceStations["B1"].WifiStatus,
		&arena.AllianceStations["B2"].WifiStatus,
		&arena.AllianceStations["B3"].WifiStatus,
	}
	arena.accessPoint.SetSettings(
		settings.ApAddress,
		settings.ApPassword,
		settings.ApChannel,
		settings.NetworkSecurityEnabled,
		accessPointWifiStatuses,
	)
	arena.networkSwitch = network.NewSwitch(settings.SwitchAddress, settings.SwitchUsername, settings.SwitchPassword)
	sccUpCommands := strings.Split(settings.SCCUpCommands, "\n")
	sccDownCommands := strings.Split(settings.SCCDownCommands, "\n")
	arena.redSCC = network.NewSCCSwitch(
		settings.RedSCCAddress,
		settings.SCCUsername,
		settings.SCCPassword,
		sccUpCommands,
		sccDownCommands,
	)
	arena.blueSCC = network.NewSCCSwitch(
		settings.BlueSCCAddress,
		settings.SCCUsername,
		settings.SCCPassword,
		sccUpCommands,
		sccDownCommands,
	)
	arena.Plc.SetAddress(settings.PlcAddress)
	if err = arena.Leds.SetAddress(settings.LedControllerAddress); err != nil {
		return err
	}
	arena.Leds.SetUniverseMode(settings.LedUniverseMode)
	arena.TbaClient = partner.NewTbaClient(settings.TbaEventCode, settings.TbaSecretId, settings.TbaSecret)
	arena.NexusClient = partner.NewNexusClient(settings.TbaEventCode, settings.NexusAutoQueueKey)
	arena.BlackmagicClient = partner.NewBlackmagicClient(settings.BlackmagicAddresses)

	// Initialize Companion client with event configurations
	companionEventConfigs := map[partner.CompanionEvent]partner.CompanionEventConfig{
		partner.EventMatchPreview: {
			Page:   settings.CompanionMatchPreviewPage,
			Row:    settings.CompanionMatchPreviewRow,
			Column: settings.CompanionMatchPreviewColumn,
		},
		partner.EventShowOverlay: {
			Page:   settings.CompanionSetAudiencePage,
			Row:    settings.CompanionSetAudienceRow,
			Column: settings.CompanionSetAudienceColumn,
		},
		partner.EventMatchStart: {
			Page:   settings.CompanionMatchStartPage,
			Row:    settings.CompanionMatchStartRow,
			Column: settings.CompanionMatchStartColumn,
		},
		partner.EventTeleopStart: {
			Page:   settings.CompanionTeleopStartPage,
			Row:    settings.CompanionTeleopStartRow,
			Column: settings.CompanionTeleopStartColumn,
		},
		partner.EventEndgameStart: {
			Page:   settings.CompanionEndgameStartPage,
			Row:    settings.CompanionEndgameStartRow,
			Column: settings.CompanionEndgameStartColumn,
		},
		partner.EventMatchEnd: {
			Page:   settings.CompanionMatchEndPage,
			Row:    settings.CompanionMatchEndRow,
			Column: settings.CompanionMatchEndColumn,
		},
		partner.EventShowFinalScore: {
			Page:   settings.CompanionPostResultPage,
			Row:    settings.CompanionPostResultRow,
			Column: settings.CompanionPostResultColumn,
		},
		partner.EventAllianceSelection: {
			Page:   settings.CompanionAllianceSelectionPage,
			Row:    settings.CompanionAllianceSelectionRow,
			Column: settings.CompanionAllianceSelectionColumn,
		},
		partner.EventMatchAbort: {
			Page:   settings.CompanionMatchAbortPage,
			Row:    settings.CompanionMatchAbortRow,
			Column: settings.CompanionMatchAbortColumn,
		},
	}
	arena.CompanionClient = partner.NewCompanionClient(
		settings.CompanionAddress,
		settings.CompanionPort,
		companionEventConfigs,
	)

	game.MatchTiming.AutoDurationSec = settings.AutoDurationSec
	game.MatchTiming.PauseDurationSec = settings.PauseDurationSec
	game.MatchTiming.TransitionShiftDurationSec = settings.TransitionShiftDurationSec
	game.MatchTiming.ShiftDurationSec = settings.ShiftDurationSec
	game.MatchTiming.EndgameDurationSec = settings.EndgameDurationSec
	game.UpdateMatchSounds()
	arena.MatchTimingNotifier.Notify()

	game.EnergizedBonusThreshold = settings.EnergizedBonusThreshold
	game.SuperchargedBonusThreshold = settings.SuperchargedBonusThreshold
	game.TraversalBonusThreshold = settings.TraversalBonusThreshold

	// Reconstruct the playoff tournament in memory.
	if err = arena.CreatePlayoffTournament(); err != nil {
		return err
	}
	if err = arena.UpdatePlayoffTournament(); err != nil {
		return err
	}

	return nil
}

// Constructs an empty playoff tournament in memory, based only on the number of alliances.
func (arena *Arena) CreatePlayoffTournament() error {
	var err error
	arena.PlayoffTournament, err = playoff.NewPlayoffTournament(
		arena.EventSettings.PlayoffType, arena.EventSettings.NumPlayoffAlliances,
	)
	return err
}

// Performs the one-time creation of all matches for the playoff tournament.
func (arena *Arena) CreatePlayoffMatches(startTime time.Time) error {
	return arena.PlayoffTournament.CreateMatchesAndBreaks(arena.Database, startTime)
}

// Traverses the playoff tournament rounds to assess winners and populate subsequent matches.
func (arena *Arena) UpdatePlayoffTournament() error {
	alliances, err := arena.Database.GetAllAlliances()
	if err != nil {
		return err
	}
	if len(alliances) > 0 {
		return arena.PlayoffTournament.UpdateMatches(arena.Database)
	}
	return nil
}

// Sets up the arena for the given match.
func (arena *Arena) LoadMatch(match *model.Match) error {
	if arena.MatchState != PreMatch && arena.MatchState != TimeoutActive {
		return fmt.Errorf("cannot load match while there is a match still in progress or with results pending")
	}

	arena.CurrentMatch = match

	loadedByNexus := false
	if match.ShouldAllowNexusSubstitution() && arena.EventSettings.NexusEnabled {
		// Attempt to get the match lineup from Nexus for FRC.
		lineup, err := arena.NexusClient.GetLineup(match.TbaMatchKey)
		if err != nil {
			log.Printf("Failed to load lineup from Nexus: %s", err.Error())
		} else {
			err = arena.SubstituteTeams(lineup[0], lineup[1], lineup[2], lineup[3], lineup[4], lineup[5])
			if err != nil {
				log.Printf("Failed to substitute teams using Nexus lineup; loading match normally: %s", err.Error())
			} else {
				log.Printf(
					"Successfully loaded lineup for match %s from Nexus: %v", match.TbaMatchKey.String(), *lineup,
				)
				loadedByNexus = true
			}
		}
	}

	if !loadedByNexus {
		err := arena.assignTeam(match.Red1, "R1")
		if err != nil {
			return err
		}
		err = arena.assignTeam(match.Red2, "R2")
		if err != nil {
			return err
		}
		err = arena.assignTeam(match.Red3, "R3")
		if err != nil {
			return err
		}
		err = arena.assignTeam(match.Blue1, "B1")
		if err != nil {
			return err
		}
		err = arena.assignTeam(match.Blue2, "B2")
		if err != nil {
			return err
		}
		err = arena.assignTeam(match.Blue3, "B3")
		if err != nil {
			return err
		}

		arena.setupNetwork(
			[6]*model.Team{
				arena.AllianceStations["R1"].Team,
				arena.AllianceStations["R2"].Team,
				arena.AllianceStations["R3"].Team,
				arena.AllianceStations["B1"].Team,
				arena.AllianceStations["B2"].Team,
				arena.AllianceStations["B3"].Team,
			},
			false,
		)
	}

	// Reset the arena state and realtime scores.
	arena.soundsPlayed = make(map[*game.MatchSound]struct{})
	arena.RedRealtimeScore = NewRealtimeScore()
	arena.BlueRealtimeScore = NewRealtimeScore()
	arena.ScoringPanelRegistry.resetScoreCommitted()
	arena.Plc.ResetMatch()
	arena.NextFoulId = 1
	arena.redWonAuto = false

	// Notify any listeners about the new match.
	arena.MatchLoadNotifier.Notify()
	arena.RealtimeScoreNotifier.Notify()
	arena.AllianceStationDisplayMode = "match"
	arena.AllianceStationDisplayModeNotifier.Notify()
	arena.ScoringStatusNotifier.Notify()

	return nil
}

// Sets a new test match containing no teams as the current match.
func (arena *Arena) LoadTestMatch() error {
	return arena.LoadMatch(&model.Match{Type: model.Test, ShortName: "T", LongName: "Test Match"})
}

// Loads the first unplayed match of the current match type.
func (arena *Arena) LoadNextMatch(startScheduledBreak bool) error {
	nextMatch, err := arena.getNextMatch(false)
	if err != nil {
		return err
	}
	if nextMatch == nil {
		return arena.LoadTestMatch()
	}
	err = arena.LoadMatch(nextMatch)
	if err != nil {
		return err
	}

	// Start the timeout timer if there is a scheduled break before this match.
	if startScheduledBreak {
		scheduledBreak, err := arena.Database.GetScheduledBreakByMatchTypeOrder(nextMatch.Type, nextMatch.TypeOrder)
		if err != nil {
			return err
		}
		if scheduledBreak != nil {
			go func() {
				time.Sleep(time.Second * scheduledBreakDelaySec)
				if err := arena.StartTimeout(scheduledBreak.Description, scheduledBreak.DurationSec); err != nil {
					log.Printf("Failed to start scheduled break timeout before match %d: %v", nextMatch.Id, err)
				}
			}()
		}
	}

	return nil
}

// Assigns the given team to the given station, also substituting it into the match record.
func (arena *Arena) SubstituteTeams(red1, red2, red3, blue1, blue2, blue3 int) error {
	if !arena.CurrentMatch.ShouldAllowSubstitution() {
		return fmt.Errorf("Can't substitute teams for qualification matches.")
	}

	if err := arena.validateTeams(red1, red2, red3, blue1, blue2, blue3); err != nil {
		return err
	}
	if err := arena.assignTeam(red1, "R1"); err != nil {
		return err
	}
	if err := arena.assignTeam(red2, "R2"); err != nil {
		return err
	}
	if err := arena.assignTeam(red3, "R3"); err != nil {
		return err
	}
	if err := arena.assignTeam(blue1, "B1"); err != nil {
		return err
	}
	if err := arena.assignTeam(blue2, "B2"); err != nil {
		return err
	}
	if err := arena.assignTeam(blue3, "B3"); err != nil {
		return err
	}

	arena.CurrentMatch.Red1 = red1
	arena.CurrentMatch.Red2 = red2
	arena.CurrentMatch.Red3 = red3
	arena.CurrentMatch.Blue1 = blue1
	arena.CurrentMatch.Blue2 = blue2
	arena.CurrentMatch.Blue3 = blue3
	arena.setupNetwork(
		[6]*model.Team{
			arena.AllianceStations["R1"].Team,
			arena.AllianceStations["R2"].Team,
			arena.AllianceStations["R3"].Team,
			arena.AllianceStations["B1"].Team,
			arena.AllianceStations["B2"].Team,
			arena.AllianceStations["B3"].Team,
		},
		false,
	)
	arena.MatchLoadNotifier.Notify()

	if arena.CurrentMatch.Type != model.Test {
		arena.Database.UpdateMatch(arena.CurrentMatch)
	}
	return nil
}

// Starts the match if all conditions are met.
func (arena *Arena) StartMatch() error {
	err := arena.checkCanStartMatch()
	if err == nil {
		// Save the match start time to the database for posterity.
		arena.CurrentMatch.StartedAt = time.Now()
		if arena.CurrentMatch.Type != model.Test {
			arena.Database.UpdateMatch(arena.CurrentMatch)
		}
		arena.updateCycleTime(arena.CurrentMatch.StartedAt)

		for _, allianceStation := range arena.AllianceStations {
			if allianceStation.Team != nil {
				err = allianceStation.startTeamMatchLog(arena.CurrentMatch)
				if err != nil {
					log.Println(err)
				}
			}
			if allianceStation.DsConn != nil {
				allianceStation.DsConn.MissedPacketCount = 0
			}

			// Save the teams that have successfully connected to the field.
			if allianceStation.Team != nil && !allianceStation.Team.HasConnected && allianceStation.DsConn != nil &&
				allianceStation.DsConn.RobotLinked {
				allianceStation.Team.HasConnected = true
				arena.Database.UpdateTeam(allianceStation.Team)
			}
		}

		arena.lastTeamLogTime = time.Time{}

		// Hold the stop lock so that a pre-match A-stop release can't land after the match has started.
		arena.stopMutex.Lock()
		arena.MatchState = StartMatch
		arena.stopMutex.Unlock()

		if arena.EventSettings.NexusAutoQueueEnabled && arena.CurrentMatch.Type != model.Test {
			go arena.NexusClient.MatchStarted(arena.CurrentMatch.LongName, arena.CurrentMatch.TypeOrder)
		}
	}
	return err
}

// Kills the current match or timeout if it is underway.
func (arena *Arena) AbortMatch() error {
	if arena.MatchState == PreMatch || arena.MatchState == PostMatch || arena.MatchState == PostTimeout {
		return fmt.Errorf("cannot abort match when it is not in progress")
	}

	if arena.MatchState == TimeoutActive {
		// Handle by advancing the timeout clock to the end and letting the regular logic deal with it.
		arena.MatchStartTime = time.Now().Add(-time.Second * time.Duration(game.MatchTiming.TimeoutDurationSec))
		return nil
	}

	arena.PlaySound("abort")
	arena.MatchState = PostMatch
	arena.matchAborted = true
	arena.matchStopTime = time.Now()
	arena.SetAudienceDisplayMode("blank")
	go arena.BlackmagicClient.StopRecording()
	go arena.CompanionClient.SendEvent(partner.EventMatchAbort)
	return nil
}

// Clears out the match and resets the arena state unless there is a match underway.
func (arena *Arena) ResetMatch() error {
	if arena.MatchState != PostMatch && arena.MatchState != PreMatch && arena.MatchState != TimeoutActive {
		return fmt.Errorf("cannot reset match while it is in progress")
	}
	if arena.MatchState != TimeoutActive {
		arena.MatchState = PreMatch
	}
	arena.closeTeamMatchLogs()
	arena.matchAborted = false
	arena.AllianceStations["R1"].Bypass = false
	arena.AllianceStations["R2"].Bypass = false
	arena.AllianceStations["R3"].Bypass = false
	arena.AllianceStations["B1"].Bypass = false
	arena.AllianceStations["B2"].Bypass = false
	arena.AllianceStations["B3"].Bypass = false
	var redEStops, blueEStops [3]bool
	if arena.Plc.IsEnabled() {
		redEStops, blueEStops = arena.Plc.GetTeamEStops()
	}
	arena.AllianceStations["R1"].EStop = redEStops[0]
	arena.AllianceStations["R2"].EStop = redEStops[1]
	arena.AllianceStations["R3"].EStop = redEStops[2]
	arena.AllianceStations["B1"].EStop = blueEStops[0]
	arena.AllianceStations["B2"].EStop = blueEStops[1]
	arena.AllianceStations["B3"].EStop = blueEStops[2]
	arena.MuteMatchSounds = false
	return nil
}

// Starts a timeout of the given duration.
func (arena *Arena) StartTimeout(description string, durationSec int) error {
	return arena.startTimeout(description, arena.currentMatchDisplayName(), durationSec)
}

// Starts an ad-hoc timeout of the given duration.
func (arena *Arena) StartAdHocTimeout(description string, nextMatchName string, durationSec int) error {
	return arena.startTimeout(description, nextMatchName, durationSec)
}

// Sets the text shown on timeout displays.
func (arena *Arena) SetTimeoutDisplay(description string, nextMatchName string) {
	arena.breakDescription = description
	arena.breakNextMatchName = nextMatchName
	arena.MatchLoadNotifier.Notify()
}

func (arena *Arena) startTimeout(description string, nextMatchName string, durationSec int) error {
	if arena.MatchState != PreMatch {
		return fmt.Errorf("cannot start timeout while there is a match still in progress or with results pending")
	}

	game.MatchTiming.TimeoutDurationSec = durationSec
	game.UpdateMatchSounds()
	arena.soundsPlayed = make(map[*game.MatchSound]struct{})
	arena.MatchTimingNotifier.Notify()
	arena.breakDescription = description
	arena.breakNextMatchName = nextMatchName
	arena.MatchLoadNotifier.Notify()
	arena.MatchState = TimeoutActive
	arena.MatchStartTime = time.Now()
	arena.LastMatchTimeSec = -1
	arena.AllianceStationDisplayMode = "timeout"
	arena.AllianceStationDisplayModeNotifier.Notify()

	if arena.EventSettings.NexusAutoQueueEnabled {
		go arena.NexusClient.BreakStarted(durationSec)
	}

	return nil
}

func (arena *Arena) currentMatchDisplayName() string {
	if arena.CurrentMatch == nil {
		return ""
	}
	name := arena.CurrentMatch.LongName
	if arena.CurrentMatch.NameDetail != "" {
		name += " - " + arena.CurrentMatch.NameDetail
	}
	return name
}

// Updates the audience display screen.
func (arena *Arena) SetAudienceDisplayMode(mode string) {
	if arena.AudienceDisplayMode != mode {
		arena.AudienceDisplayMode = mode
		arena.AudienceDisplayModeNotifier.Notify()
		if mode == "score" {
			arena.PlaySound("match_result")
			go arena.CompanionClient.SendEvent(partner.EventShowFinalScore)
		} else if mode == "allianceSelection" {
			go arena.CompanionClient.SendEvent(partner.EventAllianceSelection)
		} else if mode == "intro" {
			go arena.CompanionClient.SendEvent(partner.EventMatchPreview)
		} else if mode == "match" {
			go arena.CompanionClient.SendEvent(partner.EventShowOverlay)
		}
	}
}

// Updates the alliance station display screen.
func (arena *Arena) SetAllianceStationDisplayMode(mode string) {
	if arena.AllianceStationDisplayMode != mode {
		arena.AllianceStationDisplayMode = mode
		arena.AllianceStationDisplayModeNotifier.Notify()

		if mode == "logo" {
			arena.Leds.SetMode(led.RedMode, led.BlueMode)
		}
	}
}

// Returns the fractional number of seconds since the start of the match.
func (arena *Arena) MatchTimeSec() float64 {
	if arena.MatchState == PreMatch || arena.MatchState == StartMatch || arena.MatchState == PostMatch {
		return 0
	} else {
		return time.Since(arena.MatchStartTime).Seconds()
	}
}

// Performs a single iteration of checking inputs and timers and setting outputs accordingly to control the
// flow of a match.
func (arena *Arena) Update() {
	// Decide what state the robots need to be in, depending on where we are in the match.
	auto := false
	enabled := false
	sendDsPacket := false
	matchTimeSec := arena.MatchTimeSec()
	currentTime := time.Now()
	switch arena.MatchState {
	case PreMatch:
		auto = true
		enabled = false
		// Set all game data values to empty
		for _, allianceStation := range arena.AllianceStations {
			allianceStation.GameData = ""
		}
	case StartMatch:
		arena.MatchStartTime = time.Now()
		arena.LastMatchTimeSec = -1
		auto = true
		arena.SetAudienceDisplayMode("match")
		arena.SetAllianceStationDisplayMode("match")
		go arena.BlackmagicClient.StartRecording()
		go arena.CompanionClient.SendEvent(partner.EventMatchStart)
		arena.MatchState = AutoPeriod
		enabled = true
		sendDsPacket = true
		arena.Plc.ResetMatch()
		arena.FieldVolunteers = false
		arena.FieldReset = false
	case AutoPeriod:
		auto = true
		enabled = true
		if matchTimeSec >= game.GetDurationToAutoEnd().Seconds() {
			auto = false
			sendDsPacket = true
			arena.MatchState = PausePeriod
			enabled = false
		}
	case PausePeriod:
		auto = false
		enabled = false
		if matchTimeSec >= game.GetDurationToTeleopStart().Seconds() {
			arena.handleAutoWinner()
			arena.MatchState = TeleopPeriod
			auto = false
			enabled = true
			sendDsPacket = true
			go arena.CompanionClient.SendEvent(partner.EventTeleopStart)
		}
	case TeleopPeriod:
		auto = false
		enabled = true
		if matchTimeSec >= game.GetDurationToTeleopEnd().Seconds() {
			arena.MatchState = PostMatch
			auto = false
			enabled = false
			sendDsPacket = true
			go arena.BlackmagicClient.StopRecording()
			go arena.CompanionClient.SendEvent(partner.EventMatchEnd)
			go func() {
				// Leave the scores on the screen briefly at the end of the match.
				time.Sleep(time.Second * matchEndScoreDwellSec)
				arena.SetAudienceDisplayMode("blank")
			}()
			go func() {
				// Configure the network in advance for the next match after a delay.
				time.Sleep(time.Second * preLoadNextMatchDelaySec)
				arena.preLoadNextMatch()
			}()
		}
	case TimeoutActive:
		if matchTimeSec >= float64(game.MatchTiming.TimeoutDurationSec) {
			arena.MatchState = PostTimeout

			if arena.EventSettings.NexusAutoQueueEnabled {
				go arena.NexusClient.BreakEnded()
			}

			go func() {
				// Leave the timer on the screen briefly at the end of the timeout period.
				time.Sleep(time.Second * matchEndScoreDwellSec)
				arena.SetAudienceDisplayMode("intro")
				arena.SetAllianceStationDisplayMode("match")
			}()
		}
	case PostTimeout:
		if matchTimeSec >= float64(game.MatchTiming.TimeoutDurationSec+postTimeoutSec) {
			arena.MatchState = PreMatch
		}
	}

	// Send a match tick notification if passing an integer second threshold or if the match state changed.
	if int(matchTimeSec) != int(arena.LastMatchTimeSec) || arena.MatchState != arena.lastMatchState {
		arena.MatchTimeNotifier.Notify()
	}

	// Send a packet if at a period transition point or if it's been long enough since the last one.
	msSinceLastDsPacket := int(time.Since(arena.lastDsPacketTime).Seconds() * 1000)
	if sendDsPacket || msSinceLastDsPacket >= dsPacketPeriodMs {
		if msSinceLastDsPacket >= dsPacketWarningMs && arena.lastDsPacketTime.After(time.Time{}) {
			log.Printf("Warning: Long time since last driver station packet: %dms", msSinceLastDsPacket)
		}
		arena.sendDsPacket(auto, enabled)
		arena.ArenaStatusNotifier.Notify()
	}

	// Handle the Companion EndGameStart event.
	arena.checkEndgameStart(matchTimeSec)

	arena.handleSounds(matchTimeSec)

	oldRedScore := arena.RedRealtimeScore.CurrentScore
	oldBlueScore := arena.BlueRealtimeScore.CurrentScore
	oldRedActiveRemainingSec := arena.RedRealtimeScore.ActiveRemainingSec
	redActiveRemaining, redActiveDuration := arena.RedRealtimeScore.CurrentScore.Hub.GetActiveShiftTiming(
		arena.MatchStartTime, currentTime,
	)
	arena.RedRealtimeScore.ActiveRemainingSec = int(math.Ceil(redActiveRemaining.Seconds()))
	arena.RedRealtimeScore.ActiveDurationSec = int(math.Ceil(redActiveDuration.Seconds()))
	oldBlueActiveRemainingSec := arena.BlueRealtimeScore.ActiveRemainingSec
	blueActiveRemaining, blueActiveDuration := arena.BlueRealtimeScore.CurrentScore.Hub.GetActiveShiftTiming(
		arena.MatchStartTime, currentTime,
	)
	arena.BlueRealtimeScore.ActiveRemainingSec = int(math.Ceil(blueActiveRemaining.Seconds()))
	arena.BlueRealtimeScore.ActiveDurationSec = int(math.Ceil(blueActiveDuration.Seconds()))

	// Handle field sensors/lights/actuators.
	arena.handlePlcInputOutput()

	// Update the hub LEDs after PLC input so that a field e-stop abort is reflected in the same cycle, before
	// lastMatchState is updated (otherwise the end-of-match lighting transition would be missed).
	arena.updateHubLeds(currentTime)

	// Log after PLC input so each sample includes the latest physical DS Ethernet state.
	arena.logTeamSnapshots()

	if !oldRedScore.Equals(&arena.RedRealtimeScore.CurrentScore) ||
		!oldBlueScore.Equals(&arena.BlueRealtimeScore.CurrentScore) ||
		oldRedActiveRemainingSec != arena.RedRealtimeScore.ActiveRemainingSec ||
		oldBlueActiveRemainingSec != arena.BlueRealtimeScore.ActiveRemainingSec {
		arena.RealtimeScoreNotifier.Notify()
	}

	// Handle the team number / timer displays.
	arena.TeamSigns.Update(arena)

	arena.LastMatchTimeSec = matchTimeSec
	arena.lastMatchState = arena.MatchState
}

// Checks if the endgame warning period has started and triggers the Companion event if so.
func (arena *Arena) checkEndgameStart(matchTimeSec float64) {
	// Only check during teleop period
	if arena.MatchState != TeleopPeriod {
		return
	}

	// Calculate the time when endgame warning should start
	endgameStartTime := float64(
		game.MatchTiming.AutoDurationSec + game.MatchTiming.PauseDurationSec +
			game.GetTeleopDurationSec() - game.MatchTiming.EndgameDurationSec,
	)

	// Check if we've crossed the endgame threshold and haven't already triggered it
	if matchTimeSec >= endgameStartTime && arena.LastMatchTimeSec < endgameStartTime {
		go arena.CompanionClient.SendEvent(partner.EventEndgameStart)
	}
}

// logTeamSnapshots records one row per station-owned team log at the configured cadence while a match is active.
func (arena *Arena) logTeamSnapshots() {
	matchTimeSec := arena.MatchTimeSec()
	if matchTimeSec <= 0 {
		return
	}

	msSinceLastTeamLog := int(time.Since(arena.lastTeamLogTime).Seconds() * 1000)
	if arena.lastTeamLogTime.After(time.Time{}) && msSinceLastTeamLog < teamLogPeriodMs {
		return
	}

	// Logs are owned by stations, not DS TCP connections, so disconnected stations still get outage rows.
	for stationId, allianceStation := range arena.AllianceStations {
		if allianceStation.TeamMatchLog != nil {
			allianceStation.TeamMatchLog.LogStationSnapshot(matchTimeSec, allianceStation, stationId)
		}
	}
	arena.lastTeamLogTime = time.Now()
}

// Loops indefinitely to track and update the arena components.
func (arena *Arena) Run() {
	// Bind the shared driver station UDP socket before any loop sends control packets from it.
	arena.initializeUdpListener()

	// Start other loops in goroutines.
	go arena.listenForDriverStations()
	go arena.listenForDsUdpPackets()
	go arena.accessPoint.Run()
	go arena.Plc.Run()

	for {
		loopStartTime := time.Now()
		arena.Update()
		if time.Since(loopStartTime).Milliseconds() > arenaLoopWarningMs {
			log.Printf("Warning: Arena loop iteration took a long time: %dms", time.Since(loopStartTime).Milliseconds())
		}
		if time.Since(arena.lastPeriodicTaskTime).Seconds() >= periodicTaskPeriodSec {
			arena.lastPeriodicTaskTime = time.Now()
			go arena.runPeriodicTasks()
		}

		time.Sleep(time.Millisecond * arenaLoopPeriodMs)
	}
}

// Calculates the red alliance score summary for the given realtime snapshot.
func (arena *Arena) RedScoreSummary() *game.ScoreSummary {
	return arena.RedRealtimeScore.CurrentScore.Summarize(&arena.BlueRealtimeScore.CurrentScore)
}

// Calculates the blue alliance score summary for the given realtime snapshot.
func (arena *Arena) BlueScoreSummary() *game.ScoreSummary {
	return arena.BlueRealtimeScore.CurrentScore.Summarize(&arena.RedRealtimeScore.CurrentScore)
}

// Checks that the given teams are present in the database, allowing team ID 0 which indicates an empty spot.
func (arena *Arena) validateTeams(teamIds ...int) error {
	for _, teamId := range teamIds {
		if teamId == 0 {
			continue
		}
		team, err := arena.Database.GetTeamById(teamId)
		if err != nil {
			return err
		}
		if team == nil {
			return fmt.Errorf("Team %d is not present at the event.", teamId)
		}
	}
	return nil
}

// startTeamMatchLog opens a fresh persisted log for the station's assigned team at match start.
func (allianceStation *AllianceStation) startTeamMatchLog(match *model.Match) error {
	if allianceStation.TeamMatchLog != nil {
		// A previous log can exist after an aborted start or replay; close it before replacing the handle.
		allianceStation.TeamMatchLog.Close()
		allianceStation.TeamMatchLog = nil
	}
	if allianceStation.Team == nil {
		return nil
	}

	teamMatchLog, err := NewTeamMatchLog(allianceStation.Team.Id, match, &allianceStation.WifiStatus)
	if err != nil {
		return err
	}
	allianceStation.TeamMatchLog = teamMatchLog
	return nil
}

// closeTeamMatchLog closes the station-owned match log, if one is active.
func (allianceStation *AllianceStation) closeTeamMatchLog() {
	if allianceStation.TeamMatchLog != nil {
		allianceStation.TeamMatchLog.Close()
		allianceStation.TeamMatchLog = nil
	}
}

// closeTeamMatchLogs closes all station-owned match logs when match ownership is ending.
func (arena *Arena) closeTeamMatchLogs() {
	for _, allianceStation := range arena.AllianceStations {
		allianceStation.closeTeamMatchLog()
	}
}

// Loads a team into an alliance station, cleaning up the previous team there if there is one.
func (arena *Arena) assignTeam(teamId int, station string) error {
	// Reject invalid station values.
	if _, ok := arena.AllianceStations[station]; !ok {
		return fmt.Errorf("Invalid alliance station '%s'.", station)
	}

	// Force the A-stop to be reset by the new team if it is already pressed (if the PLC is enabled).
	arena.AllianceStations[station].aStopReset = !arena.Plc.IsEnabled()

	// An A-stop made before the match belongs to the team that made it, so don't carry it over to a different team. A
	// mid-match substitution keeps the A-stop so that it isn't released during the autonomous period.
	arena.stopMutex.Lock()
	if currentTeam := arena.AllianceStations[station].Team; isBeforeMatch(arena.MatchState) &&
		(currentTeam == nil || currentTeam.Id != teamId) {
		// A physical button that is still held keeps the A-stop.
		arena.AllianceStations[station].AStop = arena.AllianceStations[station].physicalAStop
		arena.AllianceStations[station].PreMatchAStop = false
	}
	arena.stopMutex.Unlock()
	arena.AllianceStations[station].TeamMismatch = false
	arena.AllianceStations[station].MoveToStation = ""

	// Do nothing if the station is already assigned to the requested team.
	dsConn := arena.AllianceStations[station].DsConn
	if dsConn != nil && dsConn.TeamId == teamId {
		return nil
	}
	if dsConn != nil {
		dsConn.clearWrongStationMoveTo(arena)
		dsConn.close()
		arena.AllianceStations[station].Team = nil
		arena.AllianceStations[station].DsConn = nil
	}
	arena.AllianceStations[station].closeTeamMatchLog()

	// Leave the station empty if the team number is zero.
	if teamId == 0 {
		arena.AllianceStations[station].Team = nil
		return nil
	}

	// Load the team model. If it doesn't exist, enable anonymous operation.
	team, err := arena.Database.GetTeamById(teamId)
	if err != nil {
		return err
	}
	if team == nil {
		team = &model.Team{Id: teamId}
	}

	arena.AllianceStations[station].Team = team
	return nil
}

// Returns the next match of the same type that is currently loaded, or nil if there are no more matches.
func (arena *Arena) getNextMatch(excludeCurrent bool) (*model.Match, error) {
	if arena.CurrentMatch.Type == model.Test {
		return nil, nil
	}

	matches, err := arena.Database.GetMatchesByType(arena.CurrentMatch.Type, false)
	if err != nil {
		return nil, err
	}
	for _, match := range matches {
		if !match.IsComplete() && !(excludeCurrent && match.Id == arena.CurrentMatch.Id) {
			return &match, nil
		}
	}

	// There are no matches left of the same type.
	return nil, nil
}

// Configures the field network for the next match in advance of the current match being scored and committed.
func (arena *Arena) preLoadNextMatch() {
	if arena.MatchState != PostMatch {
		// The next match has already been loaded; no need to do anything.
		return
	}

	nextMatch, err := arena.getNextMatch(true)
	if err != nil {
		log.Printf("Failed to pre-load next match: %s", err.Error())
	}
	if nextMatch == nil {
		return
	}

	teamIds := [6]int{nextMatch.Red1, nextMatch.Red2, nextMatch.Red3, nextMatch.Blue1, nextMatch.Blue2, nextMatch.Blue3}
	if nextMatch.ShouldAllowNexusSubstitution() && arena.EventSettings.NexusEnabled {
		// Attempt to get the match lineup from Nexus for FRC.
		lineup, err := arena.NexusClient.GetLineup(nextMatch.TbaMatchKey)
		if err != nil {
			log.Printf("Failed to load lineup from Nexus: %s", err.Error())
		} else {
			teamIds = *lineup
		}
	}

	var teams [6]*model.Team
	for i, teamId := range teamIds {
		if teamId == 0 {
			continue
		}
		if teams[i], err = arena.Database.GetTeamById(teamId); err != nil {
			log.Printf("Failed to get model for Team %d while pre-loading next match: %s", teamId, err.Error())
		}
	}
	arena.setupNetwork(teams, true)
	arena.TeamSigns.SetNextMatchTeams(teamIds)
}

// Enable or disable the team ethernet ports on both SCCs
func (arena *Arena) setSCCEthernetEnabled(enabled bool) {
	if arena.EventSettings.SCCManagementEnabled {
		var wg sync.WaitGroup
		wg.Add(2)

		configureSCC := func(scc *network.SCCSwitch, name string) {
			defer wg.Done()
			err := scc.SetTeamEthernetEnabled(enabled)
			if err != nil {
				log.Printf("Failed to set %s SCC enabled state to %t: %s", name, enabled, err.Error())
			}
		}
		go configureSCC(arena.redSCC, "red")
		go configureSCC(arena.blueSCC, "blue")
		wg.Wait()
	}
}

// Asynchronously reconfigures the networking hardware for the new set of teams.
func (arena *Arena) setupNetwork(teams [6]*model.Team, isPreload bool) {
	if isPreload {
		arena.preloadedTeams = &teams
	} else if arena.preloadedTeams != nil {
		preloadedTeams := *arena.preloadedTeams
		arena.preloadedTeams = nil
		if reflect.DeepEqual(teams, preloadedTeams) {
			// Skip configuring the network; this is the same set of teams that was preloaded.
			return
		}
	}

	if arena.EventSettings.NetworkSecurityEnabled {
		if err := arena.accessPoint.ConfigureTeamWifi(teams); err != nil {
			log.Printf("Failed to configure team WiFi: %s", err.Error())
		}
	}
	if arena.EventSettings.SwitchManagementEnabled || arena.EventSettings.SCCManagementEnabled {
		go func() {
			arena.setSCCEthernetEnabled(false)
			if arena.EventSettings.SwitchManagementEnabled {
				if err := arena.networkSwitch.ConfigureTeamEthernet(teams); err != nil {
					log.Printf("Failed to configure team Ethernet: %s", err.Error())
				}
			}
			arena.setSCCEthernetEnabled(true)
		}()
	}
}

// Returns nil if the match can be started, and an error otherwise.
func (arena *Arena) checkCanStartMatch() error {
	conditions := arena.getStartMatchConditions()
	if len(conditions) > 0 {
		return fmt.Errorf("cannot start match: %s", strings.Join(conditions, "; "))
	}
	return nil
}

// Returns descriptions of all conditions preventing the match from being started.
func (arena *Arena) getStartMatchConditions() []string {
	var conditions []string
	if arena.MatchState != PreMatch {
		conditions = append(
			conditions,
			"a match is still in progress or has results pending",
		)
	}

	conditions = append(
		conditions,
		arena.getAllianceStationStartConditions("R1", "R2", "R3", "B1", "B2", "B3")...,
	)

	if arena.Plc.IsEnabled() {
		if !arena.Plc.IsHealthy() {
			conditions = append(conditions, "PLC is not healthy")
		}
		if arena.Plc.GetFieldEStop() {
			conditions = append(conditions, "field emergency stop is active")
		}
		if arena.EventSettings.FtaReadySwitchRequired && !arena.Plc.IsFtaReady() {
			conditions = append(conditions, "FTA ready switch is not active")
		}
		var disconnectedArmorBlocks []string
		for name, status := range arena.Plc.GetArmorBlockStatuses() {
			if !status {
				disconnectedArmorBlocks = append(disconnectedArmorBlocks, name)
			}
		}
		sort.Strings(disconnectedArmorBlocks)
		for _, name := range disconnectedArmorBlocks {
			conditions = append(
				conditions,
				fmt.Sprintf("PLC ArmorBlock %q is not connected", name),
			)
		}
	}

	return conditions
}

func (arena *Arena) checkAllianceStationsReady(stations ...string) error {
	conditions := arena.getAllianceStationStartConditions(stations...)
	if len(conditions) > 0 {
		return fmt.Errorf("cannot start match: %s", strings.Join(conditions, "; "))
	}
	return nil
}

func (arena *Arena) getAllianceStationStartConditions(stations ...string) []string {
	var eStoppedStations, aStopNotResetStations, disconnectedStations []string
	for _, station := range stations {
		allianceStation := arena.AllianceStations[station]
		if allianceStation.EStop {
			eStoppedStations = append(eStoppedStations, station)
		}
		if !allianceStation.aStopReset {
			aStopNotResetStations = append(aStopNotResetStations, station)
		}
		if !allianceStation.Bypass {
			if allianceStation.DsConn == nil || allianceStation.DsConn.WrongStation != "" ||
				allianceStation.TeamMismatch || allianceStation.MoveToStation != "" ||
				!allianceStation.DsConn.RobotLinked {
				disconnectedStations = append(disconnectedStations, station)
			}
		}
	}

	var conditions []string
	if len(eStoppedStations) > 0 {
		conditions = append(
			conditions,
			fmt.Sprintf("an emergency stop is active (%s)", strings.Join(eStoppedStations, ", ")),
		)
	}
	if len(aStopNotResetStations) > 0 {
		conditions = append(
			conditions,
			fmt.Sprintf(
				"an autonomous stop has not been reset since the previous match (%s)",
				strings.Join(aStopNotResetStations, ", "),
			),
		)
	}
	if len(disconnectedStations) > 0 {
		conditions = append(
			conditions,
			fmt.Sprintf(
				"not all robots are connected or bypassed (%s)",
				strings.Join(disconnectedStations, ", "),
			),
		)
	}
	return conditions
}

func (arena *Arena) sendDsPacket(auto bool, enabled bool) {
	for _, allianceStation := range arena.AllianceStations {
		dsConn := allianceStation.DsConn
		if dsConn != nil {
			dsConn.Auto = auto
			dsConn.Enabled = enabled && !allianceStation.EStop && !(auto && allianceStation.AStop) &&
				!allianceStation.Bypass
			dsConn.EStop = allianceStation.EStop
			dsConn.AStop = allianceStation.AStop
			err := dsConn.update(arena, allianceStation.GameData)
			if err != nil {
				log.Printf("Unable to send driver station packet for team %d.", allianceStation.Team.Id)
			}
		}
	}
	arena.lastDsPacketTime = time.Now()
}

// Returns the alliance station identifier for the given team, or the empty string if the team is not present
// in the current match.
func (arena *Arena) getAssignedAllianceStation(teamId int) string {
	for station, allianceStation := range arena.AllianceStations {
		if allianceStation.Team != nil && allianceStation.Team.Id == teamId {
			return station
		}
	}

	return ""
}

// handleAutoWinner determines which alliance "won" the autonomous period and triggers downstream effects.
func (arena *Arena) handleAutoWinner() {
	// Calculate auto winner and propagate the result.
	redAutoFuel := arena.RedRealtimeScore.CurrentScore.Hub.GetShiftCount(game.ShiftAuto, true)
	blueAutoFuel := arena.BlueRealtimeScore.CurrentScore.Hub.GetShiftCount(game.ShiftAuto, true)
	if redAutoFuel == blueAutoFuel {
		arena.redWonAuto = rand.Intn(2) == 1
	} else {
		arena.redWonAuto = redAutoFuel > blueAutoFuel
	}
	arena.RedRealtimeScore.CurrentScore.Hub.WonAuto = arena.redWonAuto
	arena.BlueRealtimeScore.CurrentScore.Hub.WonAuto = !arena.redWonAuto

	// Populate the game data; it'll get automatically sent to the team driver stations in the next loop.
	gameData := "B"
	if arena.redWonAuto {
		gameData = "R"
	}
	for _, allianceStation := range arena.AllianceStations {
		allianceStation.GameData = gameData
	}
}

// Updates the score given new input information from the field PLC, and actuates PLC outputs accordingly.
func (arena *Arena) handlePlcInputOutput() {
	if !arena.Plc.IsEnabled() {
		// Without a PLC there are no physical stop inputs, but stops can still be latched in software (referee panel,
		// alliance station tablets), so release them at the same points as when a PLC is present.
		for station := range arena.AllianceStations {
			arena.handleTeamStop(station, false, false)
		}
		return
	}

	// Handle PLC functions that are always active.
	if arena.Plc.GetFieldEStop() && !arena.matchAborted {
		arena.AbortMatch()
	}
	redEStops, blueEStops := arena.Plc.GetTeamEStops()
	redAStops, blueAStops := arena.Plc.GetTeamAStops()
	arena.handleTeamStop("R1", redEStops[0], redAStops[0])
	arena.handleTeamStop("R2", redEStops[1], redAStops[1])
	arena.handleTeamStop("R3", redEStops[2], redAStops[2])
	arena.handleTeamStop("B1", blueEStops[0], blueAStops[0])
	arena.handleTeamStop("B2", blueEStops[1], blueAStops[1])
	arena.handleTeamStop("B3", blueEStops[2], blueAStops[2])
	redEthernets, blueEthernets := arena.Plc.GetEthernetConnected()
	arena.AllianceStations["R1"].Ethernet = redEthernets[0]
	arena.AllianceStations["R2"].Ethernet = redEthernets[1]
	arena.AllianceStations["R3"].Ethernet = redEthernets[2]
	arena.AllianceStations["B1"].Ethernet = blueEthernets[0]
	arena.AllianceStations["B2"].Ethernet = blueEthernets[1]
	arena.AllianceStations["B3"].Ethernet = blueEthernets[2]
	for _, allianceStation := range arena.AllianceStations {
		if !allianceStation.Ethernet {
			allianceStation.TeamMismatch = false
			allianceStation.MoveToStation = ""
		}
	}
	arena.Plc.SetAwardsModeLight(arena.AllianceStationDisplayMode == "logo")

	// Handle in-match PLC functions.
	redAllianceReady := arena.checkAllianceStationsReady("R1", "R2", "R3") == nil
	blueAllianceReady := arena.checkAllianceStationsReady("B1", "B2", "B3") == nil

	// Handle the evergreen PLC functions: stack lights, stack buzzer, and field reset light.
	switch arena.MatchState {
	case PreMatch:
		fallthrough
	case TimeoutActive:
		fallthrough
	case PostTimeout:
		// Set the stack light state -- solid alliance color(s) if robots are not connected, solid orange if scores are
		// not input, or blinking green if ready.
		greenStackLight := redAllianceReady && blueAllianceReady && arena.Plc.GetCycleState(2, 0, 2)
		arena.Plc.SetStackLights(!redAllianceReady, !blueAllianceReady, false, greenStackLight)
		arena.Plc.SetStackBuzzer(redAllianceReady && blueAllianceReady)

		// Turn off lights if all teams become ready.
		if redAllianceReady && blueAllianceReady {
			arena.FieldVolunteers = false
			arena.FieldReset = false
			arena.Plc.SetFieldResetLight(false)
			arena.Leds.SetMode(led.OffMode, led.OffMode)
			if arena.CurrentMatch.FieldReadyAt.IsZero() {
				arena.CurrentMatch.FieldReadyAt = time.Now()
			}
		}
	case PostMatch:
		if arena.FieldReset {
			arena.Plc.SetFieldResetLight(true)
		}
		scoreReady := arena.RedRealtimeScore.FoulsCommitted && arena.BlueRealtimeScore.FoulsCommitted &&
			arena.positionPostMatchScoreReady("red") && arena.positionPostMatchScoreReady("blue")
		arena.Plc.SetStackLights(false, false, !scoreReady, false)
	case AutoPeriod, PausePeriod, TeleopPeriod:
		arena.Plc.SetStackBuzzer(false)
		arena.Plc.SetStackLights(!redAllianceReady, !blueAllianceReady, false, true)
	}

	matchStartTime := arena.MatchStartTime
	currentTime := time.Now()
	redHubCount, blueHubCount := arena.Plc.GetHubCounts()
	arena.RedRealtimeScore.CurrentScore.Hub.UpdateState(redHubCount, matchStartTime, currentTime)
	arena.BlueRealtimeScore.CurrentScore.Hub.UpdateState(blueHubCount, matchStartTime, currentTime)

	// Run the hub motors for extra time after the match ends or is aborted to help exhaust balls, but stop them
	// immediately while the field e-stop is pressed.
	motorGracePeriod := (game.ScoringGracePeriodSec + game.MotorsOnExtraPeriodSec) * time.Second
	var motorCutoff time.Time
	if arena.matchAborted {
		motorCutoff = arena.matchStopTime.Add(motorGracePeriod)
	} else {
		motorCutoff = matchStartTime.Add(game.GetDurationToTeleopEnd() + motorGracePeriod)
	}
	motorsOn := (arena.MatchState == AutoPeriod || arena.MatchState == PausePeriod ||
		arena.MatchState == TeleopPeriod ||
		arena.MatchState == PostMatch && currentTime.Before(motorCutoff)) &&
		!arena.Plc.GetFieldEStop()
	arena.Plc.SetHubMotors(motorsOn, motorsOn)

	redHubLight, blueHubLight := arena.getHubLightStates(currentTime)
	arena.Plc.SetHubLights(redHubLight, blueHubLight)
}

func (arena *Arena) getHubLightStates(currentTime time.Time) (bool, bool) {
	switch arena.MatchState {
	case AutoPeriod, PausePeriod:
		return true, true
	case TeleopPeriod:
		redHub := &arena.RedRealtimeScore.CurrentScore.Hub
		blueHub := &arena.BlueRealtimeScore.CurrentScore.Hub
		shift, _, _, ok := redHub.GetCurrentShiftTiming(arena.MatchStartTime, currentTime)
		if !ok {
			return false, false
		}

		blinkOn := arena.Plc.GetCycleState(2, 0, 5)
		if shift == game.ShiftTransition {
			if redHub.WonAuto {
				return blinkOn, true
			}
			if blueHub.WonAuto {
				return true, blinkOn
			}
			return true, true
		}

		warningDuration := time.Duration(hubLightWarningSec) * time.Second
		redActiveRemaining, _ := redHub.GetActiveShiftTiming(arena.MatchStartTime, currentTime)
		blueActiveRemaining, _ := blueHub.GetActiveShiftTiming(arena.MatchStartTime, currentTime)
		redLight := redActiveRemaining > 0
		blueLight := blueActiveRemaining > 0
		if redLight && redActiveRemaining <= warningDuration {
			redLight = blinkOn
		}
		if blueLight && blueActiveRemaining <= warningDuration {
			blueLight = blinkOn
		}
		return redLight, blueLight
	default:
		return false, false
	}
}

// Latches the emergency stop for the given alliance station during a match.
func (arena *Arena) EStop(station string) error {
	if arena.MatchState != StartMatch && arena.MatchState != AutoPeriod && arena.MatchState != PausePeriod &&
		arena.MatchState != TeleopPeriod {
		return fmt.Errorf("cannot E-stop robot when a match is not in progress")
	}
	if _, ok := arena.AllianceStations[station]; !ok {
		return fmt.Errorf("Invalid alliance station '%s'.", station)
	}
	arena.stopMutex.Lock()
	arena.AllianceStations[station].EStop = true
	arena.stopMutex.Unlock()
	arena.ArenaStatusNotifier.Notify()
	return nil
}

// Returns true if the given match state is before the match (including during and after a timeout), when a team can
// latch or release an A-stop in software.
func isBeforeMatch(state MatchState) bool {
	return state == PreMatch || state == TimeoutActive || state == PostTimeout
}

// Latches the autonomous stop for the given alliance station before the match or during the autonomous period. The
// latch is released by handleTeamStop once the autonomous period is over, so that a robot A-stopped before the match
// stays disabled for all of the autonomous period.
func (arena *Arena) AStop(station string) error {
	if _, ok := arena.AllianceStations[station]; !ok {
		return fmt.Errorf("Invalid alliance station '%s'.", station)
	}
	arena.stopMutex.Lock()
	matchState := arena.MatchState
	if !isBeforeMatch(matchState) && matchState != StartMatch && matchState != AutoPeriod {
		arena.stopMutex.Unlock()
		return fmt.Errorf("cannot A-stop robot after the autonomous period")
	}
	allianceStation := arena.AllianceStations[station]
	if matchState != AutoPeriod {
		// Set the latch first so that the A-stop is never seen without it.
		allianceStation.PreMatchAStop = true
	}
	allianceStation.AStop = true
	arena.stopMutex.Unlock()
	arena.ArenaStatusNotifier.Notify()
	return nil
}

// Releases an A-stop that was latched in software before the match, so that a team can undo it before the match starts.
// An A-stop held by the physical button can't be released this way.
func (arena *Arena) ReleaseAStop(station string) error {
	if _, ok := arena.AllianceStations[station]; !ok {
		return fmt.Errorf("Invalid alliance station '%s'.", station)
	}
	arena.stopMutex.Lock()
	if !isBeforeMatch(arena.MatchState) {
		arena.stopMutex.Unlock()
		return fmt.Errorf("cannot release A-stop once the match has started")
	}
	allianceStation := arena.AllianceStations[station]
	// Check the physical button separately from the software latch, since both can be active at once. Releasing the
	// latch while the button is held would clear the A-stop until the next PLC cycle, during which the match could start.
	if allianceStation.physicalAStop || (!allianceStation.PreMatchAStop && allianceStation.AStop) {
		arena.stopMutex.Unlock()
		return fmt.Errorf("cannot release an A-stop that is held by the physical button")
	}
	if !allianceStation.PreMatchAStop {
		arena.stopMutex.Unlock()
		// Nothing to release.
		return nil
	}
	allianceStation.AStop = false
	allianceStation.PreMatchAStop = false
	arena.stopMutex.Unlock()
	arena.ArenaStatusNotifier.Notify()
	return nil
}

func (arena *Arena) ToggleBypass(station string) error {
	if _, ok := arena.AllianceStations[station]; !ok {
		return fmt.Errorf("Invalid alliance station '%s'.", station)
	}
	arena.AllianceStations[station].Bypass = !arena.AllianceStations[station].Bypass
	arena.ArenaStatusNotifier.Notify()
	return nil
}

func (arena *Arena) handleTeamStop(station string, eStopState, aStopState bool) {
	arena.stopMutex.Lock()
	defer arena.stopMutex.Unlock()
	allianceStation := arena.AllianceStations[station]
	if eStopState {
		allianceStation.EStop = true
	} else if arena.MatchTimeSec() == 0 && arena.MatchState != StartMatch {
		// Keep the E-stop latched until the match is over. The match time is also zero while the match is starting, but
		// an E-stop made then must not be released, since the match start runs separately from the arena loop.
		allianceStation.EStop = false
	}
	if allianceStation.physicalAStop && !aStopState {
		// The physical button always wins over the software A-stop, so letting go of it also releases a software A-stop
		// made before the match. During the autonomous period the A-stop still stays latched until the period is over.
		allianceStation.PreMatchAStop = false
	}
	allianceStation.physicalAStop = aStopState
	if aStopState {
		allianceStation.AStop = true
	} else if arena.MatchState != AutoPeriod {
		// Keep the A-stop latched until the autonomous period is over, including one made in software before the match.
		allianceStation.aStopReset = true
		holdPreMatchAStop := allianceStation.PreMatchAStop &&
			(isBeforeMatch(arena.MatchState) || arena.MatchState == StartMatch)
		if !holdPreMatchAStop {
			allianceStation.AStop = false
			allianceStation.PreMatchAStop = false
		}
	}
}

// Set the field lights and team signs to purple, if not in a match.
func (arena *Arena) SignalVolunteers() {
	if arena.MatchState != PostMatch && arena.MatchState != PreMatch && arena.MatchState != TimeoutActive {
		// Don't signal volunteers during matches.
		return
	}
	arena.FieldVolunteers = true
	arena.FieldReset = false
	arena.AllianceStationDisplayMode = "signalCount"
	arena.AllianceStationDisplayModeNotifier.Notify()
	arena.Plc.SetFieldResetLight(false)
	arena.Leds.SetMode(led.PurpleMode, led.PurpleMode)
}

// Set the field lights and team signs to green, if not in a match.
func (arena *Arena) SignalReset() {
	if arena.MatchState != PostMatch && arena.MatchState != PreMatch && arena.MatchState != TimeoutActive {
		// Don't signal reset during matches.
		return
	}
	if !arena.FieldReset {
		// Play the audio cue once, even if reset is signaled multiple times.
		arena.PlaySound("field_reset")
	}
	arena.FieldVolunteers = false
	arena.FieldReset = true
	arena.AllianceStationDisplayMode = "fieldReset"
	arena.AllianceStationDisplayModeNotifier.Notify()
	arena.Plc.SetFieldResetLight(true)
	arena.Leds.SetMode(led.GreenMode, led.GreenMode)
}

func (arena *Arena) handleSounds(matchTimeSec float64) {
	if arena.MatchState == PreMatch || arena.MatchState == TimeoutActive || arena.MatchState == PostTimeout {
		// Only apply this logic during a match.
		return
	}

	for _, sound := range game.MatchSounds {
		if sound.MatchTimeSec < 0 {
			// Skip sounds with negative timestamps; they are meant to only be triggered explicitly.
			continue
		}
		if _, ok := arena.soundsPlayed[sound]; !ok {
			if matchTimeSec >= sound.MatchTimeSec && matchTimeSec-sound.MatchTimeSec < 1 {
				arena.PlaySound(sound.Name)
				arena.soundsPlayed[sound] = struct{}{}
			}
		}
	}
}

func (arena *Arena) PlaySound(name string) {
	if !arena.MuteMatchSounds {
		arena.PlaySoundNotifier.NotifyWithMessage(name)
	}
}

func (arena *Arena) positionPostMatchScoreReady(position string) bool {
	numPanels := arena.ScoringPanelRegistry.GetNumPanels(position)
	return numPanels > 0 && arena.ScoringPanelRegistry.GetNumScoreCommitted(position) >= numPanels
}

func (arena *Arena) checkForUpdatedNexusLineup() {
	if !(arena.EventSettings.NexusEnabled && arena.CurrentMatch.ShouldAllowNexusSubstitution()) {
		return
	}

	if arena.MatchState != PreMatch {
		// Only check for an updated lineup pre-match.
		return
	}

	lineup, err := arena.NexusClient.GetLineup(arena.CurrentMatch.TbaMatchKey)
	if err != nil {
		log.Printf("Failed to load lineup from Nexus: %s", err.Error())
		return
	}

	if !arena.CurrentMatch.IsLineupEqual(lineup[0], lineup[1], lineup[2], lineup[3], lineup[4], lineup[5]) {
		log.Printf("Got updated lineup from Nexus, substituting")
		err = arena.SubstituteTeams(lineup[0], lineup[1], lineup[2], lineup[3], lineup[4], lineup[5])
		if err != nil {
			log.Printf("Failed to substitute teams using Nexus lineup: %s", err.Error())
			return
		}
		log.Printf(
			"Successfully updated lineup for match %s from Nexus: %v", arena.CurrentMatch.TbaMatchKey.String(), *lineup,
		)
	}
}

// Performs any actions that need to run at the interval specified by periodicTaskPeriodSec.
func (arena *Arena) runPeriodicTasks() {
	arena.updateEarlyLateMessage()
	arena.purgeDisconnectedDisplays()
	arena.checkForUpdatedNexusLineup()
}

// Handles audience display automation from after score post to next match intro.
func (arena *Arena) AutomateAudienceDisplay(postedMatch *model.Match) {
	// Show the score for 20 seconds before moving on.
	time.Sleep(20 * time.Second)
	if arena.AudienceDisplayMode != "score" {
		return
	}

	if arena.CurrentMatch.Type == model.Playoff {
		time.Sleep(10 * time.Second)
		isFinals := strings.Contains(postedMatch.LongName, "Final") || strings.Contains(
			postedMatch.LongName,
			"Overtime",
		)
		if !isFinals {
			arena.SetAudienceDisplayMode("bracket")
			time.Sleep(20 * time.Second)
			if arena.AudienceDisplayMode != "bracket" {
				return
			}
		}
	}

	if arena.MatchState == TimeoutActive {
		arena.SetAudienceDisplayMode("timeout")
		arena.SetAllianceStationDisplayMode("timeout")
		return
	}

	if arena.CurrentMatch.Type == model.Test {
		// No next match loaded, show the score for longer and then go into awards mode.
		time.Sleep(40 * time.Second)
		if arena.AudienceDisplayMode != "score" {
			return
		}

		arena.SetAudienceDisplayMode("logoLuma")
		arena.SetAllianceStationDisplayMode("logo")
		return
	}

	arena.SetAudienceDisplayMode("intro")
}
