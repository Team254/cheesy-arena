// Copyright 2026 Team 254. All Rights Reserved.
//
// Web routes for the team-facing E-stop and A-stop display.

package web

import (
	"fmt"
	"github.com/Team254/cheesy-arena/model"
	"github.com/Team254/cheesy-arena/websocket"
	"io"
	"log"
	"net/http"
	"time"
)

// How often a connected team E-stop display's login is checked, so that it shows a banner soon after the login stops
// being valid.
var teamEStopAuthorizationCheckPeriod = time.Second

// Renders the team-facing display at each alliance station, showing the team number and touch buttons that let the
// team E-stop or A-stop its own robot.
func (web *Web) teamEStopDisplayHandler(w http.ResponseWriter, r *http.Request) {
	if !web.enforceDisplayConfiguration(w, r, map[string]string{"station": "R1"}) {
		return
	}

	template, err := web.parseFiles("templates/team_estop_display.html")
	if err != nil {
		handleWebErr(w, err)
		return
	}

	// An invalid station still gets the page, so that the display can be reconfigured remotely, but the page shows that
	// it isn't usable and the websocket rejects any stop commands from it. Likewise, a display that isn't logged in as
	// admin gets the page, showing a link to log in, but the websocket rejects its stop commands.
	station := r.URL.Query().Get("station")
	data := struct {
		*model.EventSettings
		Station      string
		StationValid bool
		Authorized   bool
		LoginUrl     string
	}{web.arena.EventSettings, station, web.isTeamStation(station), web.requestIsAdmin(r), loginUrl(r)}
	err = template.ExecuteTemplate(w, "team_estop_display.html", data)
	if err != nil {
		handleWebErr(w, err)
		return
	}
}

// The websocket endpoint for the team E-stop display client to receive status updates and send stop commands.
func (web *Web) teamEStopDisplayWebsocketHandler(w http.ResponseWriter, r *http.Request) {
	display, err := web.registerDisplay(r)
	if err != nil {
		handleWebErr(w, err)
		return
	}
	defer web.arena.MarkDisplayDisconnected(display.DisplayConfiguration.Id)

	// Read the station once, from the same query string that the display was registered with, rather than from the
	// shared display registry on every message; a duplicate display ID or a configuration edit could otherwise make this
	// display stop a different station than the one it shows. A configuration edit reloads the display, which then
	// reconnects with its new station.
	station := r.URL.Query().Get("station")
	stationValid := web.isTeamStation(station)

	ws, err := websocket.NewWebsocket(w, r)
	if err != nil {
		handleWebErr(w, err)
		return
	}
	defer closeWebsocket(ws)

	// Tell the display whether it is logged in, and keep telling it whenever that changes (for example when the session
	// expires or the password is changed), so that it shows a banner straight away rather than only once a stop button
	// is pressed. This is sent before the notifiers start so that it is always the first message.
	if err = ws.Write("authorization", teamEStopAuthorization{web.requestIsAdmin(r)}); err != nil {
		log.Println(err)
		return
	}
	done := make(chan struct{})
	defer close(done)
	go web.watchTeamEStopAuthorization(ws, r, done)

	// Subscribe the websocket to the notifiers whose messages will be passed on to the client, in a separate goroutine.
	go ws.HandleNotifiers(
		display.Notifier,
		web.arena.MatchTimingNotifier,
		web.arena.ArenaStatusNotifier,
		web.arena.MatchLoadNotifier,
		web.arena.MatchTimeNotifier,
		web.arena.RealtimeScoreNotifier,
		web.arena.ReloadDisplaysNotifier,
	)

	// Loop, waiting for stop commands and responding to them, until the client closes the connection. The station is
	// always the one this display connected with, so a display can only ever stop its own station.
	for {
		messageType, _, err := ws.Read()
		if err != nil {
			if err == io.EOF {
				// Client has closed the connection; nothing to do here.
				return
			}
			log.Println(err)
			return
		}

		switch messageType {
		case "eStop", "aStop", "aStopRelease":
			if !stationValid {
				err = fmt.Errorf("This display is not configured for a valid alliance station ('%s').", station)
			} else if !web.requestIsAdmin(r) {
				// The stop commands control the field, so they need the same admin login as the referee panel's stop
				// controls. The display itself can still connect without it, to show status and be reconfigured remotely.
				// The login is checked on every command so that an expired session or a password change takes effect
				// without the display reconnecting.
				err = fmt.Errorf("This display must be logged in as admin to use the stop buttons.")
			} else if messageType == "eStop" {
				err = web.arena.EStop(station)
			} else if messageType == "aStop" {
				err = web.arena.AStop(station)
			} else {
				err = web.arena.ReleaseAStop(station)
			}
			// Log every stop command, accepted or not, so that there is a trace of which display stopped a team.
			result := "accepted"
			if err != nil {
				result = "rejected: " + err.Error()
			}
			log.Printf(
				"Team E-stop display %s (nickname %q, address %s, station %s) sent %s: %s",
				display.DisplayConfiguration.Id, display.DisplayConfiguration.Nickname, r.RemoteAddr, station,
				messageType, result,
			)
		default:
			err = fmt.Errorf("Invalid message type '%s'.", messageType)
		}
		if err != nil {
			writeWebsocketError(ws, err.Error())
		}
	}
}

// The message that tells a team E-stop display whether it is logged in, and so whether its stop buttons will work.
type teamEStopAuthorization struct {
	Authorized bool
}

// Checks the display's login periodically until done is closed, and sends the display its new authorization whenever it
// changes. The display has already been sent its authorization when it connected.
func (web *Web) watchTeamEStopAuthorization(ws *websocket.Websocket, r *http.Request, done <-chan struct{}) {
	authorized := web.requestIsAdmin(r)
	ticker := time.NewTicker(teamEStopAuthorizationCheckPeriod)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return
		case <-ticker.C:
			if nowAuthorized := web.requestIsAdmin(r); nowAuthorized != authorized {
				authorized = nowAuthorized
				if err := ws.Write("authorization", teamEStopAuthorization{authorized}); err != nil {
					return
				}
			}
		}
	}
}

// Returns true if the given station is one of the six team alliance stations.
func (web *Web) isTeamStation(station string) bool {
	_, ok := web.arena.AllianceStations[station]
	return ok
}
