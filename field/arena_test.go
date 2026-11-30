// Copyright 2014 Team 254. All Rights Reserved.
// Author: pat@patfairbank.com (Patrick Fairbank)

package field

import (
	"fmt"
	"github.com/Team254/cheesy-arena/game"
	"github.com/Team254/cheesy-arena/led"
	"github.com/Team254/cheesy-arena/model"
	"github.com/Team254/cheesy-arena/partner"
	"github.com/Team254/cheesy-arena/playoff"
	"github.com/Team254/cheesy-arena/tournament"
	"github.com/Team254/cheesy-arena/websocket"
	"github.com/stretchr/testify/assert"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAssignTeam(t *testing.T) {
	arena := setupTestArena(t)

	team := model.Team{Id: 254}
	err := arena.Database.CreateTeam(&team)
	assert.Nil(t, err)
	err = arena.Database.CreateTeam(&model.Team{Id: 1114})
	assert.Nil(t, err)

	err = arena.assignTeam(254, "B1")
	assert.Nil(t, err)
	assert.Equal(t, team, *arena.AllianceStations["B1"].Team)
	dummyDs := &DriverStationConnection{TeamId: 254}
	arena.AllianceStations["B1"].DsConn = dummyDs

	// Nothing should happen if the same team is assigned to the same station.
	err = arena.assignTeam(254, "B1")
	assert.Nil(t, err)
	assert.Equal(t, team, *arena.AllianceStations["B1"].Team)
	assert.NotNil(t, arena.AllianceStations["B1"])
	assert.Equal(t, dummyDs, arena.AllianceStations["B1"].DsConn) // Pointer equality

	// Test reassignment to another team.
	err = arena.assignTeam(1114, "B1")
	assert.Nil(t, err)
	assert.NotEqual(t, team, *arena.AllianceStations["B1"].Team)
	assert.Nil(t, arena.AllianceStations["B1"].DsConn)

	// Check assigning zero as the team number.
	err = arena.assignTeam(0, "R2")
	assert.Nil(t, err)
	assert.Nil(t, arena.AllianceStations["R2"].Team)
	assert.Nil(t, arena.AllianceStations["R2"].DsConn)

	// Check assigning to a non-existent station.
	err = arena.assignTeam(254, "R4")
	if assert.NotNil(t, err) {
		assert.Contains(t, err.Error(), "Invalid alliance station")
	}
}

func TestArenaCheckCanStartMatch(t *testing.T) {
	arena := setupTestArena(t)

	// Check robot state constraints.
	err := arena.checkCanStartMatch()
	if assert.NotNil(t, err) {
		assert.Contains(t, err.Error(), "cannot start match: not all robots are connected or bypassed")
	}
	arena.AllianceStations["R1"].Bypass = true
	arena.AllianceStations["R2"].Bypass = true
	arena.AllianceStations["R3"].Bypass = true
	arena.AllianceStations["B1"].Bypass = true
	arena.AllianceStations["B2"].Bypass = true
	err = arena.checkCanStartMatch()
	if assert.NotNil(t, err) {
		assert.Contains(t, err.Error(), "cannot start match: not all robots are connected or bypassed")
	}
	arena.AllianceStations["B3"].Bypass = true
	assert.Nil(t, arena.checkCanStartMatch())

	// Check PLC constraints.
	arena.Plc.SetAddress("1.2.3.4")
	err = arena.checkCanStartMatch()
	if assert.NotNil(t, err) {
		assert.Contains(t, err.Error(), "cannot start match: PLC is not healthy")
	}
	arena.Plc.SetAddress("")
	assert.Nil(t, arena.checkCanStartMatch())

	var plc FakePlc
	plc.isEnabled = true
	arena.Plc = &plc
	assert.Nil(t, arena.checkCanStartMatch())

	arena.EventSettings.FtaReadySwitchRequired = true
	err = arena.checkCanStartMatch()
	if assert.NotNil(t, err) {
		assert.Contains(t, err.Error(), "cannot start match: FTA ready switch is not active")
	}
	plc.ftaReady = true
	assert.Nil(t, arena.checkCanStartMatch())
}

func TestArenaMatchFlow(t *testing.T) {
	arena := setupTestArena(t)

	arena.Database.CreateTeam(&model.Team{Id: 254})
	assert.Nil(t, arena.assignTeam(254, "B3"))
	dummyDs := &DriverStationConnection{TeamId: 254}
	arena.AllianceStations["B3"].DsConn = dummyDs
	arena.Database.CreateTeam(&model.Team{Id: 1678})
	assert.Nil(t, arena.assignTeam(254, "R2"))
	dummyDs = &DriverStationConnection{TeamId: 1678}
	arena.AllianceStations["R2"].DsConn = dummyDs

	// Check pre-match state and packet timing.
	assert.Equal(t, PreMatch, arena.MatchState)
	arena.lastDsPacketTime = arena.lastDsPacketTime.Add(-300 * time.Millisecond)
	arena.Update()
	assert.Equal(t, true, arena.AllianceStations["B3"].DsConn.Auto)
	assert.Equal(t, false, arena.AllianceStations["B3"].DsConn.Enabled)
	lastPacketCount := arena.AllianceStations["B3"].DsConn.packetCount
	arena.lastDsPacketTime = arena.lastDsPacketTime.Add(-10 * time.Millisecond)
	arena.Update()
	assert.Equal(t, lastPacketCount, arena.AllianceStations["B3"].DsConn.packetCount)
	arena.lastDsPacketTime = arena.lastDsPacketTime.Add(-550 * time.Millisecond)
	arena.Update()
	assert.Equal(t, lastPacketCount+1, arena.AllianceStations["B3"].DsConn.packetCount)

	// Check match start, autonomous and transition to teleop.
	arena.AllianceStations["R1"].Bypass = true
	arena.AllianceStations["R2"].DsConn.RobotLinked = true
	arena.AllianceStations["R3"].Bypass = true
	arena.AllianceStations["B1"].Bypass = true
	arena.AllianceStations["B2"].Bypass = true
	arena.AllianceStations["B3"].DsConn.RobotLinked = true
	assert.Nil(t, arena.StartMatch())
	arena.Update()
	assert.Equal(t, AutoPeriod, arena.MatchState)
	assert.Equal(t, true, arena.AllianceStations["B3"].DsConn.Auto)
	assert.Equal(t, true, arena.AllianceStations["B3"].DsConn.Enabled)
	arena.Update()
	assert.Equal(t, AutoPeriod, arena.MatchState)
	assert.Equal(t, true, arena.AllianceStations["B3"].DsConn.Auto)
	assert.Equal(t, true, arena.AllianceStations["B3"].DsConn.Enabled)
	arena.Update()
	assert.Equal(t, AutoPeriod, arena.MatchState)
	assert.Equal(t, true, arena.AllianceStations["B3"].DsConn.Auto)
	assert.Equal(t, true, arena.AllianceStations["B3"].DsConn.Enabled)
	arena.MatchStartTime = time.Now().Add(
		-time.Duration(game.MatchTiming.AutoDurationSec) * time.Second,
	)
	arena.Update()
	assert.Equal(t, PausePeriod, arena.MatchState)
	assert.Equal(t, false, arena.AllianceStations["B3"].DsConn.Auto)
	assert.Equal(t, false, arena.AllianceStations["B3"].DsConn.Enabled)
	arena.Update()
	assert.Equal(t, PausePeriod, arena.MatchState)
	assert.Equal(t, false, arena.AllianceStations["B3"].DsConn.Auto)
	assert.Equal(t, false, arena.AllianceStations["B3"].DsConn.Enabled)
	arena.MatchStartTime = time.Now().Add(
		-time.Duration(
			game.MatchTiming.AutoDurationSec+game.MatchTiming.PauseDurationSec,
		) * time.Second,
	)
	arena.Update()
	assert.Equal(t, TeleopPeriod, arena.MatchState)
	assert.Equal(t, false, arena.AllianceStations["B3"].DsConn.Auto)
	assert.Equal(t, true, arena.AllianceStations["B3"].DsConn.Enabled)
	arena.Update()
	assert.Equal(t, TeleopPeriod, arena.MatchState)
	assert.Equal(t, false, arena.AllianceStations["B3"].DsConn.Auto)
	assert.Equal(t, true, arena.AllianceStations["B3"].DsConn.Enabled)

	// Check E-stop and bypass.
	arena.AllianceStations["B3"].EStop = true
	arena.lastDsPacketTime = arena.lastDsPacketTime.Add(-550 * time.Millisecond)
	arena.Update()
	assert.Equal(t, TeleopPeriod, arena.MatchState)
	assert.Equal(t, false, arena.AllianceStations["B3"].DsConn.Auto)
	assert.Equal(t, false, arena.AllianceStations["B3"].DsConn.Enabled)
	arena.AllianceStations["B3"].Bypass = true
	arena.lastDsPacketTime = arena.lastDsPacketTime.Add(-550 * time.Millisecond)
	arena.Update()
	assert.Equal(t, TeleopPeriod, arena.MatchState)
	assert.Equal(t, false, arena.AllianceStations["B3"].DsConn.Auto)
	assert.Equal(t, false, arena.AllianceStations["B3"].DsConn.Enabled)
	arena.AllianceStations["B3"].EStop = false
	arena.lastDsPacketTime = arena.lastDsPacketTime.Add(-550 * time.Millisecond)
	arena.Update()
	assert.Equal(t, TeleopPeriod, arena.MatchState)
	assert.Equal(t, false, arena.AllianceStations["B3"].DsConn.Auto)
	assert.Equal(t, false, arena.AllianceStations["B3"].DsConn.Enabled)
	arena.AllianceStations["B3"].Bypass = false
	arena.lastDsPacketTime = arena.lastDsPacketTime.Add(-550 * time.Millisecond)
	arena.Update()
	assert.Equal(t, TeleopPeriod, arena.MatchState)
	assert.Equal(t, false, arena.AllianceStations["B3"].DsConn.Auto)
	assert.Equal(t, true, arena.AllianceStations["B3"].DsConn.Enabled)

	// Check match end.
	arena.MatchStartTime = time.Now().Add(
		-time.Duration(
			game.MatchTiming.AutoDurationSec+game.MatchTiming.PauseDurationSec+game.GetTeleopDurationSec(),
		) * time.Second,
	)
	arena.Update()
	assert.Equal(t, PostMatch, arena.MatchState)
	assert.Equal(t, false, arena.AllianceStations["B3"].DsConn.Auto)
	assert.Equal(t, false, arena.AllianceStations["B3"].DsConn.Enabled)
	arena.Update()
	assert.Equal(t, PostMatch, arena.MatchState)
	assert.Equal(t, false, arena.AllianceStations["B3"].DsConn.Auto)
	assert.Equal(t, false, arena.AllianceStations["B3"].DsConn.Enabled)

	arena.AllianceStations["R1"].Bypass = true
	arena.ResetMatch()
	arena.lastDsPacketTime = arena.lastDsPacketTime.Add(-550 * time.Millisecond)
	arena.Update()
	assert.Equal(t, PreMatch, arena.MatchState)
	assert.Equal(t, true, arena.AllianceStations["B3"].DsConn.Auto)
	assert.Equal(t, false, arena.AllianceStations["B3"].DsConn.Enabled)
	assert.Equal(t, false, arena.AllianceStations["R1"].Bypass)
	err := arena.EStop("R1")
	if assert.NotNil(t, err) {
		assert.Contains(t, err.Error(), "cannot E-stop robot when")
	}
	arena.MatchState = TeleopPeriod
	assert.Nil(t, arena.EStop("R1"))
	assert.Equal(t, true, arena.AllianceStations["R1"].EStop)
	assert.NotNil(t, arena.EStop("R4"))
	arena.MatchState = PostMatch
	arena.ResetMatch()
	assert.Equal(t, false, arena.AllianceStations["R1"].EStop)
}

func TestArenaAStop(t *testing.T) {
	arena := setupTestArena(t)

	// A-stops are accepted before the match and during the autonomous period, but not afterwards.
	for _, state := range []MatchState{PausePeriod, TeleopPeriod, PostMatch} {
		arena.MatchState = state
		err := arena.AStop("R1")
		if assert.NotNil(t, err, state) {
			assert.Contains(t, err.Error(), "cannot A-stop robot after")
		}
		assert.Equal(t, false, arena.AllianceStations["R1"].AStop)
	}

	arena.MatchState = AutoPeriod
	assert.Nil(t, arena.AStop("R1"))
	assert.Equal(t, true, arena.AllianceStations["R1"].AStop)
	assert.Equal(t, false, arena.AllianceStations["R2"].AStop)
	assert.NotNil(t, arena.AStop("R4"))

	// The A-stop stays latched through the autonomous period, can't be released then, and is released afterwards.
	arena.handleTeamStop("R1", false, false)
	assert.Equal(t, true, arena.AllianceStations["R1"].AStop)
	assert.NotNil(t, arena.ReleaseAStop("R1"))
	assert.Equal(t, true, arena.AllianceStations["R1"].AStop)
	arena.MatchState = TeleopPeriod
	arena.handleTeamStop("R1", false, false)
	assert.Equal(t, false, arena.AllianceStations["R1"].AStop)
	assert.NotNil(t, arena.AStop("R1"))
}

func TestArenaPreMatchAStop(t *testing.T) {
	arena := setupTestArena(t)

	// An A-stop made before the match stays latched until the match starts, and can be released until then.
	assert.Equal(t, PreMatch, arena.MatchState)
	assert.Nil(t, arena.AStop("R1"))
	arena.handleTeamStop("R1", false, false)
	assert.Equal(t, true, arena.AllianceStations["R1"].AStop)
	assert.Nil(t, arena.ReleaseAStop("R1"))
	assert.Equal(t, false, arena.AllianceStations["R1"].AStop)
	arena.handleTeamStop("R1", false, false)
	assert.Equal(t, false, arena.AllianceStations["R1"].AStop)
	assert.NotNil(t, arena.ReleaseAStop("R4"))

	// A physical A-stop that is released before the match is still released straight away.
	arena.handleTeamStop("R2", false, true)
	assert.Equal(t, true, arena.AllianceStations["R2"].AStop)
	arena.handleTeamStop("R2", false, false)
	assert.Equal(t, false, arena.AllianceStations["R2"].AStop)

	// A pre-match A-stop doesn't carry over to a different team, but stays if the same team is loaded again.
	arena.AllianceStations["R1"].Team = &model.Team{Id: 254}
	assert.Nil(t, arena.AStop("R1"))
	assert.Nil(t, arena.assignTeam(254, "R1"))
	assert.Equal(t, true, arena.AllianceStations["R1"].AStop)
	assert.Nil(t, arena.assignTeam(1114, "R1"))
	assert.Equal(t, false, arena.AllianceStations["R1"].AStop)
	arena.handleTeamStop("R1", false, false)
	assert.Equal(t, false, arena.AllianceStations["R1"].AStop)
}

func TestArenaPreMatchAStopLatchesThroughAuto(t *testing.T) {
	for _, plcEnabled := range []bool{true, false} {
		t.Run(fmt.Sprintf("plcEnabled=%v", plcEnabled), func(t *testing.T) {
			arena := setupTestArena(t)
			var plc FakePlc
			plc.isEnabled = plcEnabled
			plc.ftaReady = true
			arena.Plc = &plc
			for _, allianceStation := range arena.AllianceStations {
				allianceStation.Bypass = true
				allianceStation.aStopReset = true
			}

			// A pre-match A-stop doesn't stop the match from starting, and stays latched through the autonomous period.
			assert.Nil(t, arena.AStop("R1"))
			arena.Update()
			assert.True(t, arena.AllianceStations["R1"].AStop)
			assert.Nil(t, arena.StartMatch())
			arena.Update()
			assert.Equal(t, AutoPeriod, arena.MatchState)
			assert.True(t, arena.AllianceStations["R1"].AStop)
			assert.NotNil(t, arena.ReleaseAStop("R1"))
			arena.Update()
			assert.True(t, arena.AllianceStations["R1"].AStop)

			// It is released as soon as the autonomous period ends.
			arena.MatchStartTime = time.Now().Add(-game.GetDurationToAutoEnd())
			arena.Update()
			assert.Equal(t, PausePeriod, arena.MatchState)
			assert.False(t, arena.AllianceStations["R1"].AStop)
		})
	}
}

func TestArenaPreMatchAStopSurvivesTimeout(t *testing.T) {
	arena := setupTestArena(t)
	for _, allianceStation := range arena.AllianceStations {
		allianceStation.Bypass = true
		allianceStation.aStopReset = true
	}

	// A pre-match A-stop stays latched through a timeout and back to the pre-match state.
	assert.Nil(t, arena.AStop("R1"))
	timeoutDurationSec := 9
	assert.Nil(t, arena.StartTimeout("Break 1", timeoutDurationSec))
	arena.Update()
	assert.Equal(t, TimeoutActive, arena.MatchState)
	assert.True(t, arena.AllianceStations["R1"].AStop)
	arena.MatchStartTime = time.Now().Add(-time.Duration(timeoutDurationSec) * time.Second)
	arena.Update()
	assert.Equal(t, PostTimeout, arena.MatchState)
	assert.True(t, arena.AllianceStations["R1"].AStop)
	arena.MatchStartTime = time.Now().Add(-time.Duration(timeoutDurationSec+postTimeoutSec) * time.Second)
	arena.Update()
	assert.Equal(t, PreMatch, arena.MatchState)
	assert.True(t, arena.AllianceStations["R1"].AStop)
	assert.True(t, arena.AllianceStations["R1"].PreMatchAStop)

	// It then stays latched through the autonomous period and is released at the end of it.
	assert.Nil(t, arena.StartMatch())
	arena.Update()
	assert.Equal(t, AutoPeriod, arena.MatchState)
	assert.True(t, arena.AllianceStations["R1"].AStop)
	arena.MatchStartTime = time.Now().Add(-game.GetDurationToAutoEnd())
	arena.Update()
	assert.Equal(t, PausePeriod, arena.MatchState)
	assert.False(t, arena.AllianceStations["R1"].AStop)
	assert.False(t, arena.AllianceStations["R1"].PreMatchAStop)
}

func TestArenaAStopDuringTimeout(t *testing.T) {
	for _, state := range []MatchState{TimeoutActive, PostTimeout} {
		t.Run(fmt.Sprintf("matchState=%d", state), func(t *testing.T) {
			arena := setupTestArena(t)
			arena.MatchState = state

			// A-stops can be made and released in software during and after a timeout.
			assert.Nil(t, arena.AStop("R1"))
			arena.handleTeamStop("R1", false, false)
			assert.True(t, arena.AllianceStations["R1"].AStop)
			assert.True(t, arena.AllianceStations["R1"].PreMatchAStop)
			assert.Nil(t, arena.ReleaseAStop("R1"))
			assert.False(t, arena.AllianceStations["R1"].AStop)
			assert.False(t, arena.AllianceStations["R1"].PreMatchAStop)
			arena.handleTeamStop("R1", false, false)
			assert.False(t, arena.AllianceStations["R1"].AStop)
		})
	}
}

func TestArenaAStopDuringStartMatch(t *testing.T) {
	arena := setupTestArena(t)
	for _, allianceStation := range arena.AllianceStations {
		allianceStation.Bypass = true
		allianceStation.aStopReset = true
	}
	assert.Nil(t, arena.StartMatch())
	assert.Equal(t, StartMatch, arena.MatchState)

	// An A-stop made as the match is starting is latched, can't be released, and lasts through the autonomous period.
	assert.Nil(t, arena.AStop("R1"))
	assert.True(t, arena.AllianceStations["R1"].PreMatchAStop)
	arena.handleTeamStop("R1", false, false)
	assert.True(t, arena.AllianceStations["R1"].AStop)
	err := arena.ReleaseAStop("R1")
	if assert.NotNil(t, err) {
		assert.Contains(t, err.Error(), "cannot release A-stop once the match has started")
	}
	arena.Update()
	assert.Equal(t, AutoPeriod, arena.MatchState)
	assert.True(t, arena.AllianceStations["R1"].AStop)
	arena.MatchStartTime = time.Now().Add(-game.GetDurationToAutoEnd())
	arena.Update()
	assert.Equal(t, PausePeriod, arena.MatchState)
	assert.False(t, arena.AllianceStations["R1"].AStop)
}

func TestArenaReleasePhysicalAStop(t *testing.T) {
	arena := setupTestArena(t)

	// An A-stop held by the physical button can't be released in software.
	arena.handleTeamStop("R1", false, true)
	assert.True(t, arena.AllianceStations["R1"].AStop)
	err := arena.ReleaseAStop("R1")
	if assert.NotNil(t, err) {
		assert.Contains(t, err.Error(), "held by the physical button")
	}
	assert.True(t, arena.AllianceStations["R1"].AStop)

	// Releasing a station that isn't A-stopped is a no-op.
	assert.Nil(t, arena.ReleaseAStop("R2"))
	assert.False(t, arena.AllianceStations["R2"].AStop)
}

func TestArenaReleaseAStopWhilePhysicalButtonHeld(t *testing.T) {
	for _, softwareFirst := range []bool{true, false} {
		arena := setupTestArena(t)

		// With both a software A-stop and the physical button active, in either order, the release is rejected without
		// waiting for the next PLC cycle, and the A-stop stays on.
		if softwareFirst {
			assert.Nil(t, arena.AStop("R1"))
			arena.handleTeamStop("R1", false, true)
		} else {
			arena.handleTeamStop("R1", false, true)
			assert.Nil(t, arena.AStop("R1"))
		}
		err := arena.ReleaseAStop("R1")
		if assert.NotNil(t, err, softwareFirst) {
			assert.Contains(t, err.Error(), "held by the physical button", softwareFirst)
		}
		assert.True(t, arena.AllianceStations["R1"].AStop, softwareFirst)
		assert.True(t, arena.AllianceStations["R1"].PreMatchAStop, softwareFirst)

		// The physical button always wins, so letting go of it releases the software A-stop too.
		arena.handleTeamStop("R1", false, false)
		assert.False(t, arena.AllianceStations["R1"].AStop, softwareFirst)
		assert.False(t, arena.AllianceStations["R1"].PreMatchAStop, softwareFirst)
		assert.Nil(t, arena.ReleaseAStop("R1"), softwareFirst)

		// A software A-stop made after the button was let go stays latched until it is released in software.
		assert.Nil(t, arena.AStop("R1"))
		arena.handleTeamStop("R1", false, false)
		assert.True(t, arena.AllianceStations["R1"].AStop, softwareFirst)
		assert.Nil(t, arena.ReleaseAStop("R1"), softwareFirst)
		assert.False(t, arena.AllianceStations["R1"].AStop, softwareFirst)
	}
}

func TestArenaPhysicalAStopReleasedDuringAuto(t *testing.T) {
	arena := setupTestArena(t)
	for _, allianceStation := range arena.AllianceStations {
		allianceStation.Bypass = true
		allianceStation.aStopReset = true
	}

	// With both a software A-stop and the physical button active going into the match, letting go of the button during
	// the autonomous period keeps the A-stop latched until the period is over, as for the physical button alone.
	assert.Nil(t, arena.AStop("R1"))
	arena.handleTeamStop("R1", false, true)
	assert.Nil(t, arena.StartMatch())
	arena.Update()
	assert.Equal(t, AutoPeriod, arena.MatchState)
	arena.handleTeamStop("R1", false, false)
	assert.True(t, arena.AllianceStations["R1"].AStop)
	assert.False(t, arena.AllianceStations["R1"].PreMatchAStop)
	arena.MatchStartTime = time.Now().Add(-game.GetDurationToAutoEnd())
	arena.Update()
	assert.Equal(t, PausePeriod, arena.MatchState)
	arena.handleTeamStop("R1", false, false)
	assert.False(t, arena.AllianceStations["R1"].AStop)
}

func TestArenaAssignTeamKeepsHeldPhysicalAStop(t *testing.T) {
	arena := setupTestArena(t)
	arena.Database.CreateTeam(&model.Team{Id: 254})

	// A new team clears a software A-stop from before the match, but not one from a physical button that is still held.
	assert.Nil(t, arena.AStop("R1"))
	arena.handleTeamStop("R1", false, true)
	assert.Nil(t, arena.assignTeam(254, "R1"))
	assert.True(t, arena.AllianceStations["R1"].AStop)
	assert.False(t, arena.AllianceStations["R1"].PreMatchAStop)
}

func TestArenaEStopDuringStartMatchWithPlcDisabled(t *testing.T) {
	arena := setupTestArena(t)
	var plc FakePlc
	plc.isEnabled = false
	arena.Plc = &plc
	for _, allianceStation := range arena.AllianceStations {
		allianceStation.Bypass = true
		allianceStation.aStopReset = true
	}
	assert.Nil(t, arena.StartMatch())
	assert.Equal(t, StartMatch, arena.MatchState)

	// An E-stop made while the match is starting stays latched, even if the arena loop releases software stops before
	// it moves on to the autonomous period.
	assert.Nil(t, arena.EStop("R1"))
	arena.handlePlcInputOutput()
	assert.True(t, arena.AllianceStations["R1"].EStop)
	arena.Update()
	assert.Equal(t, AutoPeriod, arena.MatchState)
	assert.True(t, arena.AllianceStations["R1"].EStop)

	// It is released once the match is over.
	arena.MatchState = PostMatch
	arena.handlePlcInputOutput()
	assert.False(t, arena.AllianceStations["R1"].EStop)
}

func TestArenaSubstitutionDuringAutoKeepsAStop(t *testing.T) {
	arena := setupTestArena(t)
	arena.Database.CreateTeam(&model.Team{Id: 254})
	arena.Database.CreateTeam(&model.Team{Id: 1114})
	assert.Nil(t, arena.assignTeam(254, "R1"))
	assert.Nil(t, arena.assignTeam(254, "R2"))

	// A substitution during the autonomous period doesn't release an A-stop, whether made before or during the match.
	assert.Nil(t, arena.AStop("R1"))
	arena.MatchState = AutoPeriod
	assert.Nil(t, arena.AStop("R2"))
	assert.Nil(t, arena.assignTeam(1114, "R1"))
	assert.Nil(t, arena.assignTeam(1114, "R2"))
	assert.True(t, arena.AllianceStations["R1"].AStop)
	assert.True(t, arena.AllianceStations["R1"].PreMatchAStop)
	assert.True(t, arena.AllianceStations["R2"].AStop)
	arena.handleTeamStop("R1", false, false)
	arena.handleTeamStop("R2", false, false)
	assert.True(t, arena.AllianceStations["R1"].AStop)
	assert.True(t, arena.AllianceStations["R2"].AStop)
}

func TestHandleTeamStopAStop(t *testing.T) {
	// With the physical A-stop released, a pre-match software A-stop is held before the match and as it starts, every
	// A-stop is held during the autonomous period, and all are released otherwise.
	testCases := []struct {
		matchState     MatchState
		preMatchAStop  bool
		wantAStop      bool
		wantLatch      bool
		wantAStopReset bool
	}{
		{PreMatch, false, false, false, true},
		{PreMatch, true, true, true, true},
		{StartMatch, false, false, false, true},
		{StartMatch, true, true, true, true},
		{AutoPeriod, false, true, false, false},
		{AutoPeriod, true, true, true, false},
		{PausePeriod, false, false, false, true},
		{PausePeriod, true, false, false, true},
		{TeleopPeriod, false, false, false, true},
		{TeleopPeriod, true, false, false, true},
		{PostMatch, false, false, false, true},
		{PostMatch, true, false, false, true},
		{TimeoutActive, false, false, false, true},
		{TimeoutActive, true, true, true, true},
		{PostTimeout, false, false, false, true},
		{PostTimeout, true, true, true, true},
	}
	for _, physicalAStop := range []bool{false, true} {
		for _, testCase := range testCases {
			name := fmt.Sprintf(
				"matchState=%d/preMatchAStop=%v/physical=%v", testCase.matchState, testCase.preMatchAStop, physicalAStop,
			)
			t.Run(name, func(t *testing.T) {
				arena := setupTestArena(t)
				arena.MatchState = testCase.matchState
				allianceStation := arena.AllianceStations["R1"]
				allianceStation.AStop = true
				allianceStation.PreMatchAStop = testCase.preMatchAStop
				allianceStation.aStopReset = false

				arena.handleTeamStop("R1", false, physicalAStop)
				if physicalAStop {
					// A held physical A-stop always stops the robot and leaves the latch and reset state alone.
					assert.True(t, allianceStation.AStop)
					assert.Equal(t, testCase.preMatchAStop, allianceStation.PreMatchAStop)
					assert.False(t, allianceStation.aStopReset)
				} else {
					assert.Equal(t, testCase.wantAStop, allianceStation.AStop)
					assert.Equal(t, testCase.wantLatch, allianceStation.PreMatchAStop)
					assert.Equal(t, testCase.wantAStopReset, allianceStation.aStopReset)
				}
			})
		}
	}
}

func TestSoftwareStopsAreReleased(t *testing.T) {
	for _, plcEnabled := range []bool{true, false} {
		t.Run(fmt.Sprintf("plcEnabled=%v", plcEnabled), func(t *testing.T) {
			arena := setupTestArena(t)
			var plc FakePlc
			plc.isEnabled = plcEnabled
			plc.ftaReady = true
			arena.Plc = &plc
			for _, allianceStation := range arena.AllianceStations {
				allianceStation.Bypass = true
			}
			assert.Nil(t, arena.StartMatch())
			arena.Update()
			assert.Equal(t, AutoPeriod, arena.MatchState)

			// Both stops stay latched while the autonomous period is running.
			assert.Nil(t, arena.AStop("R1"))
			assert.Nil(t, arena.EStop("B1"))
			arena.Update()
			assert.True(t, arena.AllianceStations["R1"].AStop)
			assert.True(t, arena.AllianceStations["B1"].EStop)

			// The A-stop is released as soon as the autonomous period ends; the E-stop is not.
			arena.MatchStartTime = time.Now().Add(-game.GetDurationToAutoEnd())
			arena.Update()
			assert.Equal(t, PausePeriod, arena.MatchState)
			assert.False(t, arena.AllianceStations["R1"].AStop)
			assert.True(t, arena.AllianceStations["B1"].EStop)

			arena.MatchStartTime = time.Now().Add(-game.GetDurationToTeleopStart())
			arena.Update()
			assert.Equal(t, TeleopPeriod, arena.MatchState)
			assert.False(t, arena.AllianceStations["R1"].AStop)
			assert.True(t, arena.AllianceStations["B1"].EStop)

			// The E-stop is released when the match ends.
			arena.MatchStartTime = time.Now().Add(-game.GetDurationToTeleopEnd())
			arena.Update()
			assert.Equal(t, PostMatch, arena.MatchState)
			assert.False(t, arena.AllianceStations["B1"].EStop)
		})
	}
}

func TestArenaStateEnforcement(t *testing.T) {
	arena := setupTestArena(t)

	arena.AllianceStations["R1"].Bypass = true
	arena.AllianceStations["R2"].Bypass = true
	arena.AllianceStations["R3"].Bypass = true
	arena.AllianceStations["B1"].Bypass = true
	arena.AllianceStations["B2"].Bypass = true
	arena.AllianceStations["B3"].Bypass = true

	err := arena.LoadMatch(new(model.Match))
	assert.Nil(t, err)
	err = arena.AbortMatch()
	if assert.NotNil(t, err) {
		assert.Contains(t, err.Error(), "cannot abort match when")
	}
	err = arena.StartMatch()
	assert.Nil(t, err)
	err = arena.LoadMatch(new(model.Match))
	if assert.NotNil(t, err) {
		assert.Contains(t, err.Error(), "cannot load match while")
	}
	err = arena.StartMatch()
	if assert.NotNil(t, err) {
		assert.Contains(t, err.Error(), "cannot start match: a match is still in progress")
	}
	err = arena.ResetMatch()
	if assert.NotNil(t, err) {
		assert.Contains(t, err.Error(), "cannot reset match while")
	}
	arena.MatchState = AutoPeriod
	err = arena.LoadMatch(new(model.Match))
	if assert.NotNil(t, err) {
		assert.Contains(t, err.Error(), "cannot load match while")
	}
	err = arena.StartMatch()
	if assert.NotNil(t, err) {
		assert.Contains(t, err.Error(), "cannot start match: a match is still in progress")
	}
	err = arena.ResetMatch()
	if assert.NotNil(t, err) {
		assert.Contains(t, err.Error(), "cannot reset match while")
	}
	arena.MatchState = PausePeriod
	err = arena.LoadMatch(new(model.Match))
	if assert.NotNil(t, err) {
		assert.Contains(t, err.Error(), "cannot load match while")
	}
	err = arena.StartMatch()
	if assert.NotNil(t, err) {
		assert.Contains(t, err.Error(), "cannot start match: a match is still in progress")
	}
	err = arena.ResetMatch()
	if assert.NotNil(t, err) {
		assert.Contains(t, err.Error(), "cannot reset match while")
	}
	arena.MatchState = TeleopPeriod
	err = arena.LoadMatch(new(model.Match))
	if assert.NotNil(t, err) {
		assert.Contains(t, err.Error(), "cannot load match while")
	}
	err = arena.StartMatch()
	if assert.NotNil(t, err) {
		assert.Contains(t, err.Error(), "cannot start match: a match is still in progress")
	}
	err = arena.ResetMatch()
	if assert.NotNil(t, err) {
		assert.Contains(t, err.Error(), "cannot reset match while")
	}
	arena.MatchState = PostMatch
	err = arena.LoadMatch(new(model.Match))
	if assert.NotNil(t, err) {
		assert.Contains(t, err.Error(), "cannot load match while")
	}
	err = arena.StartMatch()
	if assert.NotNil(t, err) {
		assert.Contains(t, err.Error(), "cannot start match: a match is still in progress")
	}
	err = arena.AbortMatch()
	if assert.NotNil(t, err) {
		assert.Contains(t, err.Error(), "cannot abort match when")
	}

	err = arena.ResetMatch()
	assert.Nil(t, err)
	assert.Equal(t, PreMatch, arena.MatchState)
	err = arena.ResetMatch()
	assert.Nil(t, err)
	err = arena.LoadMatch(new(model.Match))
	assert.Nil(t, err)
}

func TestMatchStartRobotLinkEnforcement(t *testing.T) {
	arena := setupTestArena(t)

	arena.Database.CreateTeam(&model.Team{Id: 101})
	arena.Database.CreateTeam(&model.Team{Id: 102})
	arena.Database.CreateTeam(&model.Team{Id: 103})
	arena.Database.CreateTeam(&model.Team{Id: 104})
	arena.Database.CreateTeam(&model.Team{Id: 105})
	arena.Database.CreateTeam(&model.Team{Id: 106})
	match := model.Match{Red1: 101, Red2: 102, Red3: 103, Blue1: 104, Blue2: 105, Blue3: 106}
	arena.Database.CreateMatch(&match)

	err := arena.LoadMatch(&match)
	assert.Nil(t, err)
	arena.AllianceStations["R1"].DsConn = &DriverStationConnection{TeamId: 101}
	arena.AllianceStations["R2"].DsConn = &DriverStationConnection{TeamId: 102}
	arena.AllianceStations["R3"].DsConn = &DriverStationConnection{TeamId: 103}
	arena.AllianceStations["B1"].DsConn = &DriverStationConnection{TeamId: 104}
	arena.AllianceStations["B2"].DsConn = &DriverStationConnection{TeamId: 105}
	arena.AllianceStations["B3"].DsConn = &DriverStationConnection{TeamId: 106}
	for _, station := range arena.AllianceStations {
		station.DsConn.RobotLinked = true
	}
	err = arena.StartMatch()
	assert.Nil(t, err)
	arena.MatchState = PreMatch

	// Check with a single team E-stopped, A-stopped, not linked, and bypassed.
	arena.AllianceStations["R1"].EStop = true
	err = arena.StartMatch()
	if assert.NotNil(t, err) {
		assert.Contains(t, err.Error(), "an emergency stop is active")
	}
	arena.AllianceStations["R1"].EStop = false
	arena.AllianceStations["R1"].aStopReset = false
	arena.AllianceStations["R1"].AStop = true
	err = arena.StartMatch()
	if assert.NotNil(t, err) {
		assert.Contains(t, err.Error(), "an autonomous stop has not been reset since the previous match")
	}
	arena.AllianceStations["R1"].aStopReset = true
	arena.AllianceStations["R1"].DsConn.RobotLinked = false
	err = arena.StartMatch()
	if assert.NotNil(t, err) {
		assert.Contains(t, err.Error(), "not all robots are connected or bypassed")
	}
	arena.AllianceStations["R1"].Bypass = true
	err = arena.StartMatch()
	assert.Nil(t, err)
	arena.AllianceStations["R1"].Bypass = false
	arena.MatchState = PreMatch

	// Check with a team missing.
	err = arena.assignTeam(0, "R1")
	assert.Nil(t, err)
	err = arena.StartMatch()
	if assert.NotNil(t, err) {
		assert.Contains(t, err.Error(), "not all robots are connected or bypassed")
	}
	arena.AllianceStations["R1"].Bypass = true
	err = arena.StartMatch()
	assert.Nil(t, err)
	arena.MatchState = PreMatch

	// Check with no teams present.
	arena.LoadMatch(new(model.Match))
	err = arena.StartMatch()
	if assert.NotNil(t, err) {
		assert.Contains(t, err.Error(), "not all robots are connected or bypassed")
	}
	arena.AllianceStations["R1"].Bypass = true
	arena.AllianceStations["R2"].Bypass = true
	arena.AllianceStations["R3"].Bypass = true
	arena.AllianceStations["B1"].Bypass = true
	arena.AllianceStations["B2"].Bypass = true
	arena.AllianceStations["B3"].Bypass = true
	arena.AllianceStations["B3"].EStop = true
	err = arena.StartMatch()
	if assert.NotNil(t, err) {
		assert.Contains(t, err.Error(), "an emergency stop is active")
	}
	arena.AllianceStations["B3"].EStop = false
	err = arena.StartMatch()
	assert.Nil(t, err)
}

func TestLoadNextMatch(t *testing.T) {
	arena := setupTestArena(t)

	arena.Database.CreateTeam(&model.Team{Id: 1114})
	practiceMatch1 := model.Match{Type: model.Practice, TypeOrder: 1}
	practiceMatch2 := model.Match{Type: model.Practice, TypeOrder: 2, Status: game.RedWonMatch}
	practiceMatch3 := model.Match{Type: model.Practice, TypeOrder: 3}
	arena.Database.CreateMatch(&practiceMatch1)
	arena.Database.CreateMatch(&practiceMatch2)
	arena.Database.CreateMatch(&practiceMatch3)
	qualificationMatch1 := model.Match{Type: model.Qualification, TypeOrder: 1, Status: game.BlueWonMatch}
	qualificationMatch2 := model.Match{Type: model.Qualification, TypeOrder: 2}
	arena.Database.CreateMatch(&qualificationMatch1)
	arena.Database.CreateMatch(&qualificationMatch2)

	// Test match should be followed by another, empty test match.
	assert.Equal(t, 0, arena.CurrentMatch.Id)
	err := arena.SubstituteTeams(1114, 0, 0, 0, 0, 0)
	assert.Nil(t, err)
	arena.CurrentMatch.Status = game.TieMatch
	err = arena.LoadNextMatch(false)
	assert.Nil(t, err)
	assert.Equal(t, 0, arena.CurrentMatch.Id)
	assert.Equal(t, 0, arena.CurrentMatch.Red1)
	assert.Equal(t, false, arena.CurrentMatch.IsComplete())

	// Other matches should be loaded by type until they're all complete.
	err = arena.LoadMatch(&practiceMatch2)
	assert.Nil(t, err)
	err = arena.LoadNextMatch(false)
	assert.Nil(t, err)
	assert.Equal(t, practiceMatch1.Id, arena.CurrentMatch.Id)
	practiceMatch1.Status = game.RedWonMatch
	arena.Database.UpdateMatch(&practiceMatch1)
	err = arena.LoadNextMatch(false)
	assert.Nil(t, err)
	assert.Equal(t, practiceMatch3.Id, arena.CurrentMatch.Id)
	practiceMatch3.Status = game.BlueWonMatch
	arena.Database.UpdateMatch(&practiceMatch3)
	err = arena.LoadNextMatch(false)
	assert.Nil(t, err)
	assert.Equal(t, 0, arena.CurrentMatch.Id)
	assert.Equal(t, model.Test, arena.CurrentMatch.Type)

	err = arena.LoadMatch(&qualificationMatch1)
	assert.Nil(t, err)
	err = arena.LoadNextMatch(false)
	assert.Nil(t, err)
	assert.Equal(t, qualificationMatch2.Id, arena.CurrentMatch.Id)
}

func TestSubstituteTeam(t *testing.T) {
	arena := setupTestArena(t)
	tournament.CreateTestAlliances(arena.Database, 2)
	arena.PlayoffTournament, _ = playoff.NewPlayoffTournament(
		arena.EventSettings.PlayoffType, arena.EventSettings.NumPlayoffAlliances,
	)

	arena.Database.CreateTeam(&model.Team{Id: 101})
	arena.Database.CreateTeam(&model.Team{Id: 102})
	arena.Database.CreateTeam(&model.Team{Id: 103})
	arena.Database.CreateTeam(&model.Team{Id: 104})
	arena.Database.CreateTeam(&model.Team{Id: 105})
	arena.Database.CreateTeam(&model.Team{Id: 106})
	arena.Database.CreateTeam(&model.Team{Id: 107})

	// Substitute teams into test match.
	err := arena.SubstituteTeams(0, 0, 0, 101, 0, 0)
	assert.Nil(t, err)
	assert.Equal(t, 101, arena.CurrentMatch.Blue1)
	assert.Equal(t, 101, arena.AllianceStations["B1"].Team.Id)
	err = arena.assignTeam(104, "R4")
	if assert.NotNil(t, err) {
		assert.Contains(t, err.Error(), "Invalid alliance station")
	}

	// Substitute teams into practice match.
	match := model.Match{Type: model.Practice, Red1: 101, Red2: 102, Red3: 103, Blue1: 104, Blue2: 105, Blue3: 106}
	arena.Database.CreateMatch(&match)
	arena.LoadMatch(&match)
	err = arena.SubstituteTeams(107, 102, 103, 104, 105, 106)
	assert.Nil(t, err)
	assert.Equal(t, 107, arena.CurrentMatch.Red1)
	assert.Equal(t, 107, arena.AllianceStations["R1"].Team.Id)
	matchResult := model.NewMatchResult()
	matchResult.MatchId = arena.CurrentMatch.Id

	// Check that substitution is disallowed in qualification matches.
	match = model.Match{Type: model.Qualification, Red1: 101, Red2: 102, Red3: 103, Blue1: 104, Blue2: 105, Blue3: 106}
	arena.Database.CreateMatch(&match)
	arena.LoadMatch(&match)
	err = arena.SubstituteTeams(107, 102, 103, 104, 105, 106)
	if assert.NotNil(t, err) {
		assert.Contains(t, err.Error(), "Can't substitute teams for qualification matches.")
	}
	match = model.Match{Type: model.Playoff, Red1: 101, Red2: 102, Red3: 103, Blue1: 104, Blue2: 105, Blue3: 106}
	arena.Database.CreateMatch(&match)
	arena.LoadMatch(&match)
	assert.Nil(t, arena.SubstituteTeams(107, 102, 103, 104, 105, 106))

	// Check that loading a nonexistent team fails.
	err = arena.SubstituteTeams(101, 102, 103, 104, 105, 108)
	if assert.NotNil(t, err) {
		assert.Equal(t, err.Error(), "Team 108 is not present at the event.")
	}
}

func TestLoadTeamsFromNexus(t *testing.T) {
	arena := setupTestArena(t)

	for i := 1; i <= 12; i++ {
		arena.Database.CreateTeam(&model.Team{Id: 100 + i})
	}
	match := model.Match{
		Type:        model.Practice,
		Red1:        101,
		Red2:        102,
		Red3:        103,
		Blue1:       104,
		Blue2:       105,
		Blue3:       106,
		TbaMatchKey: model.TbaMatchKey{CompLevel: "p", SetNumber: 0, MatchNumber: 1},
	}
	arena.Database.CreateMatch(&match)

	assertTeams := func(red1, red2, red3, blue1, blue2, blue int) {
		assert.Equal(t, red1, arena.CurrentMatch.Red1)
		assert.Equal(t, red2, arena.CurrentMatch.Red2)
		assert.Equal(t, red3, arena.CurrentMatch.Red3)
		assert.Equal(t, blue1, arena.CurrentMatch.Blue1)
		assert.Equal(t, blue2, arena.CurrentMatch.Blue2)
		assert.Equal(t, blue, arena.CurrentMatch.Blue3)
		assert.Equal(t, red1, arena.AllianceStations["R1"].Team.Id)
		assert.Equal(t, red2, arena.AllianceStations["R2"].Team.Id)
		assert.Equal(t, red3, arena.AllianceStations["R3"].Team.Id)
		assert.Equal(t, blue1, arena.AllianceStations["B1"].Team.Id)
		assert.Equal(t, blue2, arena.AllianceStations["B2"].Team.Id)
		assert.Equal(t, blue, arena.AllianceStations["B3"].Team.Id)
	}

	// Sanity check that the match loads correctly without Nexus enabled.
	assert.Nil(t, arena.LoadMatch(&match))
	assertTeams(101, 102, 103, 104, 105, 106)

	// Mock the Nexus server.
	nexusServer := httptest.NewServer(
		http.HandlerFunc(
			func(w http.ResponseWriter, r *http.Request) {
				if strings.Contains(r.URL.String(), "/api/v1/event/my_event_code/match/p1/lineup") {
					w.Write([]byte("{\"red\":[\"112\",\"111\",\"110\"],\"blue\":[\"109\",\"108\",\"107\"]}"))
				} else {
					http.Error(w, "Match not found", 404)
				}
			},
		),
	)
	defer nexusServer.Close()
	arena.NexusClient = partner.NewNexusClient("my_event_code", "auto_queue_key")
	arena.NexusClient.BaseUrl = nexusServer.URL
	arena.EventSettings.NexusEnabled = true

	// Check that the correct teams are loaded from Nexus.
	assert.Nil(t, arena.LoadMatch(&match))
	assertTeams(112, 111, 110, 109, 108, 107)

	// Check with a match that Nexus doesn't know about.
	match = model.Match{
		Type:        model.Practice,
		Red1:        106,
		Red2:        105,
		Red3:        104,
		Blue1:       103,
		Blue2:       102,
		Blue3:       101,
		TbaMatchKey: model.TbaMatchKey{CompLevel: "p", SetNumber: 0, MatchNumber: 2},
	}
	arena.Database.CreateMatch(&match)
	assert.Nil(t, arena.LoadMatch(&match))
	assertTeams(106, 105, 104, 103, 102, 101)
}

func TestArenaTimeout(t *testing.T) {
	arena := setupTestArena(t)

	// Test regular ending of timeout.
	timeoutDurationSec := 9
	assert.Nil(t, arena.StartTimeout("Break 1", timeoutDurationSec))
	assert.Equal(t, timeoutDurationSec, game.MatchTiming.TimeoutDurationSec)
	assert.Equal(t, TimeoutActive, arena.MatchState)
	assert.Equal(t, "Break 1", arena.breakDescription)
	assert.Equal(t, "Test Match", arena.breakNextMatchName)
	arena.MatchStartTime = time.Now().Add(-time.Duration(timeoutDurationSec) * time.Second)
	arena.Update()
	assert.Equal(t, PostTimeout, arena.MatchState)
	arena.MatchStartTime = time.Now().Add(-time.Duration(timeoutDurationSec+postTimeoutSec) * time.Second)
	arena.Update()
	assert.Equal(t, PreMatch, arena.MatchState)

	// Test ad-hoc timeout display text.
	timeoutDurationSec = 14
	assert.Nil(t, arena.StartAdHocTimeout("Repair Break", "", timeoutDurationSec))
	assert.Equal(t, "Repair Break", arena.breakDescription)
	assert.Equal(t, "", arena.breakNextMatchName)
	arena.SetTimeoutDisplay("Inspection Break", "Practice 1")
	assert.Equal(t, "Inspection Break", arena.breakDescription)
	assert.Equal(t, "Practice 1", arena.breakNextMatchName)
	arena.MatchStartTime = time.Now().Add(-time.Duration(timeoutDurationSec) * time.Second)
	arena.Update()
	assert.Equal(t, PostTimeout, arena.MatchState)
	arena.MatchStartTime = time.Now().Add(-time.Duration(timeoutDurationSec+postTimeoutSec) * time.Second)
	arena.Update()
	assert.Equal(t, PreMatch, arena.MatchState)

	// Test early cancellation of timeout.
	timeoutDurationSec = 28
	assert.Nil(t, arena.StartTimeout("Break 2", timeoutDurationSec))
	assert.Equal(t, "Break 2", arena.breakDescription)
	assert.Equal(t, TimeoutActive, arena.MatchState)
	assert.Equal(t, timeoutDurationSec, game.MatchTiming.TimeoutDurationSec)
	assert.Nil(t, arena.AbortMatch())
	arena.Update()
	assert.Equal(t, PostTimeout, arena.MatchState)
	arena.MatchStartTime = time.Now().Add(-time.Duration(timeoutDurationSec+postTimeoutSec) * time.Second)
	arena.Update()
	assert.Equal(t, PreMatch, arena.MatchState)

	// Test that timeout can't be started during a match.
	arena.AllianceStations["R1"].Bypass = true
	arena.AllianceStations["R2"].Bypass = true
	arena.AllianceStations["R3"].Bypass = true
	arena.AllianceStations["B1"].Bypass = true
	arena.AllianceStations["B2"].Bypass = true
	arena.AllianceStations["B3"].Bypass = true
	assert.Nil(t, arena.StartMatch())
	arena.Update()
	assert.NotNil(t, arena.StartTimeout("Timeout", 1))
	assert.NotEqual(t, TimeoutActive, arena.MatchState)
	assert.Equal(t, timeoutDurationSec, game.MatchTiming.TimeoutDurationSec)
	arena.MatchStartTime = time.Now().Add(
		-time.Duration(
			game.MatchTiming.AutoDurationSec+game.MatchTiming.PauseDurationSec+game.GetTeleopDurationSec(),
		) * time.Second,
	)
	for arena.MatchState != PostMatch {
		arena.Update()
		assert.NotNil(t, arena.StartTimeout("Timeout", 1))
	}

	// Test that a match can be loaded during a timeout.
	assert.Nil(t, arena.ResetMatch())
	assert.Nil(t, arena.LoadTestMatch())
	assert.Nil(t, arena.StartTimeout("Break 2", 10))
	assert.Equal(t, TimeoutActive, arena.MatchState)
	match := model.Match{
		Type: model.Playoff, ShortName: "F1", Red1: 1, Red2: 2, Red3: 3, Blue1: 4, Blue2: 5, Blue3: 6,
	}
	assert.Nil(t, arena.Database.CreateMatch(&match))
	assert.Nil(t, arena.LoadMatch(&match))
	assert.Equal(t, TimeoutActive, arena.MatchState)
	assert.Equal(t, match, *arena.CurrentMatch)
}

func TestSaveTeamHasConnected(t *testing.T) {
	arena := setupTestArena(t)

	arena.Database.CreateTeam(&model.Team{Id: 101})
	arena.Database.CreateTeam(&model.Team{Id: 102})
	arena.Database.CreateTeam(&model.Team{Id: 103})
	arena.Database.CreateTeam(&model.Team{Id: 104})
	arena.Database.CreateTeam(&model.Team{Id: 105})
	arena.Database.CreateTeam(&model.Team{Id: 106, City: "San Jose", HasConnected: true})
	match := model.Match{Red1: 101, Red2: 102, Red3: 103, Blue1: 104, Blue2: 105, Blue3: 106}
	arena.Database.CreateMatch(&match)
	arena.LoadMatch(&match)
	arena.AllianceStations["R1"].DsConn = &DriverStationConnection{TeamId: 101}
	arena.AllianceStations["R1"].Bypass = true
	arena.AllianceStations["R2"].DsConn = &DriverStationConnection{TeamId: 102, RobotLinked: true}
	arena.AllianceStations["R3"].DsConn = &DriverStationConnection{TeamId: 103}
	arena.AllianceStations["R3"].Bypass = true
	arena.AllianceStations["B1"].DsConn = &DriverStationConnection{TeamId: 104}
	arena.AllianceStations["B1"].Bypass = true
	arena.AllianceStations["B2"].DsConn = &DriverStationConnection{TeamId: 105, RobotLinked: true}
	arena.AllianceStations["B3"].DsConn = &DriverStationConnection{TeamId: 106, RobotLinked: true}
	arena.AllianceStations["B3"].Team.City = "Sand Hosay" // Change some other field to verify that it isn't saved.
	assert.Nil(t, arena.StartMatch())

	// Check that the connection status was saved for the teams that just linked for the first time.
	teams, _ := arena.Database.GetAllTeams()
	if assert.Equal(t, 6, len(teams)) {
		assert.False(t, teams[0].HasConnected)
		assert.True(t, teams[1].HasConnected)
		assert.False(t, teams[2].HasConnected)
		assert.False(t, teams[3].HasConnected)
		assert.True(t, teams[4].HasConnected)
		assert.True(t, teams[5].HasConnected)
		assert.Equal(t, "San Jose", teams[5].City)
	}
}

func TestPlcEStopAStop(t *testing.T) {
	arena := setupTestArena(t)
	var plc FakePlc
	plc.isEnabled = true
	plc.ftaReady = true
	arena.Plc = &plc

	arena.Database.CreateTeam(&model.Team{Id: 254})
	err := arena.assignTeam(254, "R1")
	assert.Nil(t, err)
	dummyDs := &DriverStationConnection{TeamId: 254}
	arena.AllianceStations["R1"].DsConn = dummyDs
	arena.Database.CreateTeam(&model.Team{Id: 148})
	err = arena.assignTeam(148, "R2")
	assert.Nil(t, err)
	dummyDs = &DriverStationConnection{TeamId: 148}
	arena.AllianceStations["R2"].DsConn = dummyDs

	arena.AllianceStations["R1"].DsConn.RobotLinked = true
	arena.AllianceStations["R1"].aStopReset = true
	arena.AllianceStations["R2"].DsConn.RobotLinked = true
	arena.AllianceStations["R2"].aStopReset = true
	arena.AllianceStations["R3"].Bypass = true
	arena.AllianceStations["R3"].aStopReset = true
	arena.AllianceStations["B1"].Bypass = true
	arena.AllianceStations["B1"].aStopReset = true
	arena.AllianceStations["B2"].Bypass = true
	arena.AllianceStations["B2"].aStopReset = true
	arena.AllianceStations["B3"].Bypass = true
	arena.AllianceStations["B3"].aStopReset = true
	err = arena.StartMatch()
	assert.Nil(t, err)
	arena.Update()
	assert.Equal(t, AutoPeriod, arena.MatchState)
	assert.Equal(t, true, arena.AllianceStations["R1"].DsConn.Enabled)

	// Press the R1 A-stop.
	plc.redAStops[0] = true
	plc.redEStops[0] = false
	plc.redAStops[1] = false
	plc.redEStops[1] = false
	arena.Update()
	assert.Equal(t, true, arena.AllianceStations["R1"].AStop)
	assert.Equal(t, false, arena.AllianceStations["R1"].EStop)
	assert.Equal(t, false, arena.AllianceStations["R2"].AStop)
	assert.Equal(t, false, arena.AllianceStations["R2"].EStop)
	arena.lastDsPacketTime = time.Unix(0, 0) // Force a DS packet.
	arena.Update()
	assert.Equal(t, false, arena.AllianceStations["R1"].DsConn.Enabled)
	assert.Equal(t, false, arena.AllianceStations["R1"].DsConn.EStop)
	assert.Equal(t, true, arena.AllianceStations["R1"].DsConn.AStop)
	assert.Equal(t, true, arena.AllianceStations["R2"].DsConn.Enabled)

	// Unpress the R1 A-stop and press the R2 E-stop.
	plc.redAStops[0] = false
	plc.redEStops[0] = false
	plc.redAStops[1] = false
	plc.redEStops[1] = true
	arena.Update()
	assert.Equal(t, true, arena.AllianceStations["R1"].AStop)
	assert.Equal(t, false, arena.AllianceStations["R1"].EStop)
	assert.Equal(t, false, arena.AllianceStations["R2"].AStop)
	assert.Equal(t, true, arena.AllianceStations["R2"].EStop)
	arena.lastDsPacketTime = time.Unix(0, 0) // Force a DS packet.
	arena.Update()
	assert.Equal(t, false, arena.AllianceStations["R1"].DsConn.Enabled)
	assert.Equal(t, false, arena.AllianceStations["R1"].DsConn.EStop)
	assert.Equal(t, true, arena.AllianceStations["R1"].DsConn.AStop)
	assert.Equal(t, false, arena.AllianceStations["R2"].DsConn.Enabled)
	assert.Equal(t, true, arena.AllianceStations["R2"].DsConn.EStop)
	assert.Equal(t, false, arena.AllianceStations["R2"].DsConn.AStop)

	// Unpress the R2 E-stop.
	plc.redAStops[0] = false
	plc.redEStops[0] = false
	plc.redAStops[1] = false
	plc.redEStops[1] = false
	arena.Update()
	assert.Equal(t, true, arena.AllianceStations["R1"].AStop)
	assert.Equal(t, false, arena.AllianceStations["R1"].EStop)
	assert.Equal(t, false, arena.AllianceStations["R2"].AStop)
	assert.Equal(t, true, arena.AllianceStations["R2"].EStop)
	arena.lastDsPacketTime = time.Unix(0, 0) // Force a DS packet.
	arena.Update()
	assert.Equal(t, false, arena.AllianceStations["R1"].DsConn.Enabled)
	assert.Equal(t, false, arena.AllianceStations["R2"].DsConn.Enabled)

	// Transition into the teleop period without any stops.
	arena.MatchStartTime = time.Now().Add(
		-time.Duration(game.MatchTiming.AutoDurationSec) * time.Second,
	)
	arena.Update()
	assert.Equal(t, PausePeriod, arena.MatchState)
	arena.MatchStartTime = time.Now().Add(
		-time.Duration(
			game.MatchTiming.AutoDurationSec+game.MatchTiming.PauseDurationSec,
		) * time.Second,
	)
	arena.Update()
	assert.Equal(t, false, arena.AllianceStations["R1"].AStop)
	assert.Equal(t, false, arena.AllianceStations["R1"].EStop)
	assert.Equal(t, false, arena.AllianceStations["R2"].AStop)
	assert.Equal(t, true, arena.AllianceStations["R2"].EStop)
	arena.lastDsPacketTime = time.Unix(0, 0) // Force a DS packet.
	arena.Update()
	assert.Equal(t, TeleopPeriod, arena.MatchState)
	assert.Equal(t, true, arena.AllianceStations["R1"].DsConn.Enabled)
	assert.Equal(t, false, arena.AllianceStations["R2"].DsConn.Enabled)

	// Press the R1 E-stop and the R2 A-stop.
	plc.redAStops[0] = false
	plc.redEStops[0] = true
	plc.redAStops[1] = true
	plc.redEStops[1] = false
	arena.Update()
	assert.Equal(t, false, arena.AllianceStations["R1"].AStop)
	assert.Equal(t, true, arena.AllianceStations["R1"].EStop)
	assert.Equal(t, true, arena.AllianceStations["R2"].AStop)
	assert.Equal(t, true, arena.AllianceStations["R2"].EStop)
	arena.lastDsPacketTime = time.Unix(0, 0) // Force a DS packet.
	arena.Update()
	assert.Equal(t, false, arena.AllianceStations["R1"].DsConn.Enabled)
	assert.Equal(t, false, arena.AllianceStations["R2"].DsConn.Enabled)

	// Ensure the other stations A-stops are working as well.
	plc.redAStops[2] = true
	plc.redEStops[2] = false
	plc.blueAStops[0] = true
	plc.blueEStops[0] = false
	plc.blueAStops[1] = true
	plc.blueEStops[1] = false
	plc.blueAStops[2] = true
	plc.blueEStops[2] = false
	arena.Update()
	assert.Equal(t, true, arena.AllianceStations["R3"].AStop)
	assert.Equal(t, false, arena.AllianceStations["R3"].EStop)
	assert.Equal(t, true, arena.AllianceStations["B1"].AStop)
	assert.Equal(t, false, arena.AllianceStations["B1"].EStop)
	assert.Equal(t, true, arena.AllianceStations["B2"].AStop)
	assert.Equal(t, false, arena.AllianceStations["B2"].EStop)
	assert.Equal(t, true, arena.AllianceStations["B3"].AStop)
	assert.Equal(t, false, arena.AllianceStations["B3"].EStop)

	// Ensure the other stations E-stops are working as well.
	plc.redAStops[2] = false
	plc.redEStops[2] = true
	plc.blueAStops[0] = false
	plc.blueEStops[0] = true
	plc.blueAStops[1] = false
	plc.blueEStops[1] = true
	plc.blueAStops[2] = false
	plc.blueEStops[2] = true
	arena.Update()
	assert.Equal(t, false, arena.AllianceStations["R3"].AStop)
	assert.Equal(t, true, arena.AllianceStations["R3"].EStop)
	assert.Equal(t, false, arena.AllianceStations["B1"].AStop)
	assert.Equal(t, true, arena.AllianceStations["B1"].EStop)
	assert.Equal(t, false, arena.AllianceStations["B2"].AStop)
	assert.Equal(t, true, arena.AllianceStations["B2"].EStop)
	assert.Equal(t, false, arena.AllianceStations["B3"].AStop)
	assert.Equal(t, true, arena.AllianceStations["B3"].EStop)

	// Ensure unpressed E-stops are cleared at the end of the match.
	arena.MatchStartTime = time.Now().Add(
		-time.Duration(
			game.MatchTiming.AutoDurationSec+game.MatchTiming.PauseDurationSec+game.GetTeleopDurationSec(),
		) * time.Second,
	)
	arena.Update()
	plc.blueEStops[2] = false
	arena.Update()
	assert.Equal(t, true, arena.AllianceStations["R1"].EStop)
	assert.Equal(t, false, arena.AllianceStations["R2"].EStop)
	assert.Equal(t, true, arena.AllianceStations["R3"].EStop)
	assert.Equal(t, true, arena.AllianceStations["B1"].EStop)
	assert.Equal(t, true, arena.AllianceStations["B2"].EStop)
	assert.Equal(t, false, arena.AllianceStations["B3"].EStop)
}

func TestPlcEStopAStopWithPlcDisabled(t *testing.T) {
	arena := setupTestArena(t)
	var plc FakePlc
	plc.isEnabled = false
	arena.Plc = &plc

	arena.Database.CreateTeam(&model.Team{Id: 254})
	err := arena.assignTeam(254, "R1")
	assert.Nil(t, err)
	arena.AllianceStations["R1"].DsConn = &DriverStationConnection{TeamId: 254}
	arena.AllianceStations["R2"].DsConn = &DriverStationConnection{TeamId: 1323}

	arena.AllianceStations["R1"].DsConn.RobotLinked = true
	arena.AllianceStations["R2"].DsConn.RobotLinked = true
	arena.AllianceStations["R3"].Bypass = true
	arena.AllianceStations["B1"].Bypass = true
	arena.AllianceStations["B2"].Bypass = true
	arena.AllianceStations["B3"].Bypass = true
	assert.Nil(t, arena.StartMatch())
	arena.Update()
	assert.Equal(t, AutoPeriod, arena.MatchState)
	assert.Equal(t, true, arena.AllianceStations["R1"].DsConn.Enabled)

	plc.redEStops[0] = true
	plc.redAStops[1] = true
	arena.Update()
	assert.Equal(t, false, arena.AllianceStations["R1"].AStop)
	assert.Equal(t, false, arena.AllianceStations["R1"].EStop)
	assert.Equal(t, true, arena.AllianceStations["R1"].DsConn.Enabled)
	assert.Equal(t, false, arena.AllianceStations["R2"].AStop)
	assert.Equal(t, false, arena.AllianceStations["R2"].EStop)
	assert.Equal(t, true, arena.AllianceStations["R2"].DsConn.Enabled)
}

func TestPlcFieldEStop(t *testing.T) {
	arena := setupTestArena(t)
	var plc FakePlc
	plc.isEnabled = true
	plc.ftaReady = true
	arena.Plc = &plc

	arena.AllianceStations["R1"].Bypass = true
	arena.AllianceStations["R2"].Bypass = true
	arena.AllianceStations["R3"].Bypass = true
	arena.AllianceStations["B1"].Bypass = true
	arena.AllianceStations["B2"].Bypass = true
	arena.AllianceStations["B3"].Bypass = true
	assert.Nil(t, arena.StartMatch())
	arena.Update()
	assert.Equal(t, AutoPeriod, arena.MatchState)

	plc.fieldEStop = true
	arena.Update()
	assert.True(t, arena.matchAborted)
	assert.Equal(t, PostMatch, arena.MatchState)
}

func TestPlcFieldEStopWithPlcDisabled(t *testing.T) {
	arena := setupTestArena(t)
	var plc FakePlc
	plc.isEnabled = false
	arena.Plc = &plc

	arena.AllianceStations["R1"].Bypass = true
	arena.AllianceStations["R2"].Bypass = true
	arena.AllianceStations["R3"].Bypass = true
	arena.AllianceStations["B1"].Bypass = true
	arena.AllianceStations["B2"].Bypass = true
	arena.AllianceStations["B3"].Bypass = true
	assert.Nil(t, arena.StartMatch())
	arena.Update()
	assert.Equal(t, AutoPeriod, arena.MatchState)

	plc.fieldEStop = true
	arena.Update()
	assert.False(t, arena.matchAborted)
	assert.Equal(t, AutoPeriod, arena.MatchState)
}

func TestPlcMatchCycleEvergreen(t *testing.T) {
	arena := setupTestArena(t)
	var plc FakePlc
	plc.isEnabled = true
	plc.ftaReady = true
	arena.Plc = &plc

	arena.Update()
	assert.Equal(t, [4]bool{true, true, false, false}, plc.stackLights)

	arena.AllianceStations["R1"].Bypass = true
	arena.AllianceStations["R2"].Bypass = true
	arena.AllianceStations["B1"].Bypass = true
	arena.AllianceStations["B2"].Bypass = true
	arena.Update()
	assert.Equal(t, [4]bool{true, true, false, false}, plc.stackLights)

	arena.AllianceStations["R3"].Bypass = true
	arena.Update()
	assert.Equal(t, [4]bool{false, true, false, false}, plc.stackLights)
	assert.Equal(t, false, plc.stackLightBuzzer)

	// All teams are ready.
	arena.AllianceStations["B3"].Bypass = true
	plc.cycleState = true
	arena.Update()
	assert.Equal(t, [4]bool{false, false, false, true}, plc.stackLights)
	assert.Equal(t, true, plc.stackLightBuzzer)

	// Green light when blink cycle is off.
	plc.cycleState = false
	arena.Update()
	assert.Equal(t, [4]bool{false, false, false, false}, plc.stackLights)

	// Start the match.
	assert.Nil(t, arena.StartMatch())
	arena.Update()
	assert.Equal(t, AutoPeriod, arena.MatchState)
	assert.Equal(t, [4]bool{false, false, false, true}, plc.stackLights)
	assert.Equal(t, false, plc.stackLightBuzzer)

	// End the match.
	arena.MatchStartTime = time.Now().Add(
		-time.Duration(
			game.MatchTiming.AutoDurationSec+game.MatchTiming.PauseDurationSec+game.GetTeleopDurationSec(),
		) * time.Second,
	)
	arena.Update()
	arena.Update()
	arena.Update()
	assert.Equal(t, PostMatch, arena.MatchState)
	assert.Equal(t, [4]bool{false, false, true, false}, plc.stackLights)
	assert.Equal(t, false, plc.fieldResetLight)

	// Ready the score.
	arena.RedRealtimeScore.FoulsCommitted = true
	arena.BlueRealtimeScore.FoulsCommitted = true
	redWs := &websocket.Websocket{}
	arena.ScoringPanelRegistry.RegisterPanel("red", redWs)
	arena.ScoringPanelRegistry.SetScoreCommitted("red", redWs)
	arena.Update()
	assert.Equal(t, [4]bool{false, false, true, false}, plc.stackLights)
	blueWs := &websocket.Websocket{}
	arena.ScoringPanelRegistry.RegisterPanel("blue", blueWs)
	arena.ScoringPanelRegistry.SetScoreCommitted("blue", blueWs)
	arena.Update()
	assert.Equal(t, [4]bool{false, false, false, false}, plc.stackLights)

	arena.FieldReset = true
	arena.Update()
	assert.Equal(t, true, plc.fieldResetLight)

	assert.Equal(t, false, plc.awardsModeLight)

	arena.SetAllianceStationDisplayMode("logo")
	arena.Update()
	assert.Equal(t, true, plc.awardsModeLight)

	arena.SetAllianceStationDisplayMode("match")
	arena.Update()
	assert.Equal(t, false, plc.awardsModeLight)
}

func TestPlcMatchCycleGameSpecific(t *testing.T) {
	arena := setupTestArena(t)
	var plc FakePlc
	plc.isEnabled = true
	plc.ftaReady = true
	arena.Plc = &plc
	assertHubLights := func(red, blue bool) {
		assert.Equal(t, red, plc.redHubLight)
		assert.Equal(t, blue, plc.blueHubLight)
	}
	assertHubLedModes := func(red, blue led.Mode) {
		redMode, blueMode := arena.Leds.GetModes()
		assert.Equal(t, red, redMode)
		assert.Equal(t, blue, blueMode)
	}

	// Hub counts should be ignored before a match has started, motors should stay off, and the LEDs should signal
	// field reset.
	arena.SignalReset()
	assert.Equal(t, PreMatch, arena.MatchState)
	plc.redHubCount = 5
	plc.blueHubCount = 8
	arena.Update()
	assert.Equal(t, game.Hub{}, arena.RedRealtimeScore.CurrentScore.Hub)
	assert.Equal(t, game.Hub{}, arena.BlueRealtimeScore.CurrentScore.Hub)
	assert.False(t, plc.redHubMotor)
	assert.False(t, plc.blueHubMotor)
	assertHubLights(false, false)
	assertHubLedModes(led.GreenMode, led.GreenMode)
	plc.redHubCount = 0
	plc.blueHubCount = 0

	arena.AllianceStations["R1"].Bypass = true
	arena.AllianceStations["R2"].Bypass = true
	arena.AllianceStations["R3"].Bypass = true
	arena.AllianceStations["B1"].Bypass = true
	arena.AllianceStations["B2"].Bypass = true
	arena.AllianceStations["B3"].Bypass = true
	arena.Update()
	assert.Nil(t, arena.StartMatch())
	arena.Update()
	assert.Equal(t, AutoPeriod, arena.MatchState)
	assert.True(t, plc.redHubMotor)
	assert.True(t, plc.blueHubMotor)
	assertHubLights(true, true)
	assertHubLedModes(led.RedStartupMode, led.BlueStartupMode)

	redHub := &arena.RedRealtimeScore.CurrentScore.Hub
	blueHub := &arena.BlueRealtimeScore.CurrentScore.Hub

	// Auto counts accrue in the auto bucket.
	plc.redHubCount = 3
	plc.blueHubCount = 1
	arena.Update()
	assert.Equal(t, [game.ShiftCount]int{3, 0, 0, 0, 0, 0, 0}, redHub.ShiftCounts)
	assert.Equal(t, [game.ShiftCount]int{1, 0, 0, 0, 0, 0, 0}, blueHub.ShiftCounts)

	// After teleop starts, counts land in the transition bucket.
	durationToTeleopStart := time.Duration(
		game.MatchTiming.AutoDurationSec+game.MatchTiming.PauseDurationSec,
	) * time.Second
	arena.MatchStartTime = time.Now().Add(
		-time.Duration(game.MatchTiming.AutoDurationSec)*time.Second -
			time.Duration(game.MatchTiming.PauseDurationSec)*time.Second/2,
	)
	arena.Update()
	assert.Equal(t, PausePeriod, arena.MatchState)
	assert.True(t, plc.redHubMotor)
	assert.True(t, plc.blueHubMotor)
	assertHubLights(true, true)

	plc.cycleState = true
	arena.MatchStartTime = time.Now().Add(-durationToTeleopStart - time.Millisecond)
	arena.Update()
	assert.Equal(t, TeleopPeriod, arena.MatchState)
	assert.True(t, plc.redHubMotor)
	assert.True(t, plc.blueHubMotor)
	assert.True(t, redHub.WonAuto)
	assert.False(t, blueHub.WonAuto)
	assertHubLights(true, true)
	assertHubLedModes(led.RedAdvantageMode, led.BlueMode)

	plc.cycleState = false
	arena.MatchStartTime = time.Now().Add(-durationToTeleopStart - time.Millisecond)
	arena.Update()
	assertHubLights(false, true)

	arena.MatchStartTime = time.Now().Add(-durationToTeleopStart - 5*time.Second)
	plc.redHubCount = 5
	plc.blueHubCount = 2
	arena.Update()
	assert.Equal(t, TeleopPeriod, arena.MatchState)
	assert.Equal(t, [game.ShiftCount]int{3, 2, 0, 0, 0, 0, 0}, redHub.ShiftCounts)
	assert.Equal(t, [game.ShiftCount]int{1, 1, 0, 0, 0, 0, 0}, blueHub.ShiftCounts)
	assertHubLights(false, true)
	assertHubLedModes(led.RedAdvantageMode, led.BlueMode)

	arena.MatchStartTime = time.Now().Add(
		-(durationToTeleopStart +
			time.Duration(game.MatchTiming.TransitionShiftDurationSec+game.MatchTiming.ShiftDurationSec)*time.Second -
			2*time.Second),
	)
	arena.Update()
	assertHubLights(false, false)

	plc.cycleState = true
	arena.MatchStartTime = time.Now().Add(
		-(durationToTeleopStart +
			time.Duration(game.MatchTiming.TransitionShiftDurationSec+game.MatchTiming.ShiftDurationSec)*time.Second -
			2*time.Second),
	)
	arena.Update()
	assertHubLights(false, true)

	// Subsequent teleop shifts should bucket counts by the configured shift timing.
	arena.MatchStartTime = time.Now().Add(
		-(durationToTeleopStart +
			time.Duration(game.MatchTiming.TransitionShiftDurationSec)*time.Second +
			5*time.Second),
	)
	plc.redHubCount = 8
	plc.blueHubCount = 4
	arena.Update()
	assert.Equal(t, [game.ShiftCount]int{3, 2, 3, 0, 0, 0, 0}, redHub.ShiftCounts)
	assert.Equal(t, [game.ShiftCount]int{1, 1, 2, 0, 0, 0, 0}, blueHub.ShiftCounts)
	assertHubLights(false, true)
	assertHubLedModes(led.OffMode, led.BlueMode)

	arena.MatchStartTime = time.Now().Add(
		-(durationToTeleopStart +
			time.Duration(game.MatchTiming.TransitionShiftDurationSec+game.MatchTiming.ShiftDurationSec)*time.Second +
			5*time.Second),
	)
	plc.redHubCount = 9
	plc.blueHubCount = 7
	arena.Update()
	assert.Equal(t, [game.ShiftCount]int{3, 2, 3, 1, 0, 0, 0}, redHub.ShiftCounts)
	assert.Equal(t, [game.ShiftCount]int{1, 1, 2, 3, 0, 0, 0}, blueHub.ShiftCounts)
	assertHubLights(true, false)
	assertHubLedModes(led.RedMode, led.OffMode)

	durationToTeleopEnd := time.Duration(
		game.MatchTiming.AutoDurationSec+game.MatchTiming.PauseDurationSec+game.GetTeleopDurationSec(),
	) * time.Second

	plc.cycleState = false
	arena.MatchStartTime = time.Now().Add(-durationToTeleopEnd + 2*time.Second)
	arena.Update()
	assert.Equal(t, TeleopPeriod, arena.MatchState)
	assertHubLights(false, false)

	plc.cycleState = true
	arena.MatchStartTime = time.Now().Add(-durationToTeleopEnd + 2*time.Second)
	arena.Update()
	assertHubLights(true, true)

	// Motors stay on briefly after the match to exhaust remaining Fuel.
	arena.MatchStartTime = time.Now().Add(-durationToTeleopEnd - 1*time.Second)
	arena.Update()
	assert.Equal(t, PostMatch, arena.MatchState)
	assert.True(t, plc.redHubMotor)
	assert.True(t, plc.blueHubMotor)
	assertHubLights(false, false)
	assertHubLedModes(led.WhiteMode, led.WhiteMode)

	arena.MatchStartTime = time.Now().Add(
		-durationToTeleopEnd -
			time.Duration(game.ScoringGracePeriodSec+game.MotorsOnExtraPeriodSec)*time.Second +
			time.Millisecond,
	)
	arena.Update()
	assert.True(t, plc.redHubMotor)
	assert.True(t, plc.blueHubMotor)
	assertHubLights(false, false)

	arena.MatchStartTime = time.Now().Add(
		-durationToTeleopEnd -
			time.Duration(game.ScoringGracePeriodSec+game.MotorsOnExtraPeriodSec)*time.Second -
			time.Millisecond,
	)
	arena.Update()
	assert.False(t, plc.redHubMotor)
	assert.False(t, plc.blueHubMotor)
	assertHubLights(false, false)
}

func TestSignalVolunteers(t *testing.T) {
	arena := setupTestArena(t)
	assertHubLedModes := func(red, blue led.Mode) {
		redMode, blueMode := arena.Leds.GetModes()
		assert.Equal(t, red, redMode)
		assert.Equal(t, blue, blueMode)
	}

	// Test that SignalVolunteers only works in PreMatch and PostMatch states.
	for _, state := range []MatchState{StartMatch, AutoPeriod, PausePeriod, TeleopPeriod, PostTimeout} {
		arena.MatchState = state
		arena.FieldVolunteers = false
		arena.Leds.SetMode(led.OffMode, led.OffMode)
		arena.SignalVolunteers()
		assert.False(t, arena.FieldVolunteers)
		assert.NotEqual(t, "signalCount", arena.AllianceStationDisplayMode)
		assertHubLedModes(led.OffMode, led.OffMode)
	}

	// Test SignalVolunteers in PreMatch state.
	arena.MatchState = PreMatch
	arena.FieldReset = true
	arena.AllianceStationDisplayMode = "match"
	arena.SignalVolunteers()
	assert.True(t, arena.FieldVolunteers)
	assert.False(t, arena.FieldReset)
	assert.Equal(t, "signalCount", arena.AllianceStationDisplayMode)
	assertHubLedModes(led.PurpleMode, led.PurpleMode)

	// Test SignalVolunteers in PostMatch state.
	arena.MatchState = PostMatch
	arena.FieldVolunteers = false
	arena.FieldReset = false
	arena.AllianceStationDisplayMode = "match"
	arena.SignalVolunteers()
	assert.True(t, arena.FieldVolunteers)
	assert.False(t, arena.FieldReset)
	assert.Equal(t, "signalCount", arena.AllianceStationDisplayMode)
	assertHubLedModes(led.PurpleMode, led.PurpleMode)
}

func TestSignalReset(t *testing.T) {
	arena := setupTestArena(t)
	assertHubLedModes := func(red, blue led.Mode) {
		redMode, blueMode := arena.Leds.GetModes()
		assert.Equal(t, red, redMode)
		assert.Equal(t, blue, blueMode)
	}

	// Test that SignalReset only works in PreMatch and PostMatch states.
	for _, state := range []MatchState{StartMatch, AutoPeriod, PausePeriod, TeleopPeriod, PostTimeout} {
		arena.MatchState = state
		arena.FieldReset = false
		arena.FieldVolunteers = false
		arena.AllianceStationDisplayMode = "match"
		arena.Leds.SetMode(led.OffMode, led.OffMode)
		arena.SignalReset()
		assert.False(t, arena.FieldReset)
		assert.False(t, arena.FieldVolunteers)
		assert.NotEqual(t, "fieldReset", arena.AllianceStationDisplayMode)
		assertHubLedModes(led.OffMode, led.OffMode)
	}

	// Test SignalReset in PreMatch state.
	arena.MatchState = PreMatch
	arena.FieldReset = false
	arena.FieldVolunteers = true
	arena.AllianceStationDisplayMode = "match"
	arena.SignalReset()
	assert.False(t, arena.FieldVolunteers)
	assert.True(t, arena.FieldReset)
	assert.Equal(t, "fieldReset", arena.AllianceStationDisplayMode)
	assertHubLedModes(led.GreenMode, led.GreenMode)

	// Test SignalReset in PostMatch state.
	arena.MatchState = PostMatch
	arena.FieldReset = false
	arena.FieldVolunteers = true
	arena.AllianceStationDisplayMode = "match"
	arena.SignalReset()
	assert.False(t, arena.FieldVolunteers)
	assert.True(t, arena.FieldReset)
	assert.Equal(t, "fieldReset", arena.AllianceStationDisplayMode)
	assertHubLedModes(led.GreenMode, led.GreenMode)
}
