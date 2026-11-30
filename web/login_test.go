// Copyright 2018 Team 254. All Rights Reserved.
// Author: pat@patfairbank.com (Patrick Fairbank)

package web

import (
	"github.com/Team254/cheesy-arena/model"
	"github.com/stretchr/testify/assert"
	"strings"
	"testing"
	"time"
)

func TestLoginDisplay(t *testing.T) {
	web := setupTestWeb(t)
	web.arena.EventSettings.AdminPassword = "admin"

	// Check that hitting a protected page redirects to the login.
	recorder := web.getHttpResponse("/match_play?p1=v1&p2=v2")
	assert.Equal(t, 307, recorder.Code)
	assert.Equal(t, "/login?redirect=%2Fmatch_play%3Fp1%3Dv1%26p2%3Dv2", recorder.Header().Get("Location"))

	recorder = web.getHttpResponse("/login?redirect=%2Fmatch_play%3Fp1%3Dv1%26p2%3Dv2")
	assert.Equal(t, 200, recorder.Code)
	assert.Contains(t, recorder.Body.String(), "Log In - Untitled Event - Cheesy Arena")

	// Check logging in with the wrong username and right password.
	recorder = web.postHttpResponse(
		"/login?redirect=%2Fmatch_play%3Fp1%3Dv1%26p2%3Dv2", "username=blorpy&password=reader",
	)
	assert.Equal(t, 200, recorder.Code)
	assert.Contains(t, recorder.Body.String(), "Invalid login credentials.")

	// Check logging in with the right username and wrong password.
	recorder = web.postHttpResponse(
		"/login?redirect=%2Fmatch_play%3Fp1%3Dv1%26p2%3Dv2", "username=admin&password=blorpy",
	)
	assert.Equal(t, 200, recorder.Code)
	assert.Contains(t, recorder.Body.String(), "Invalid login credentials.")

	// Check logging in with the right username and password.
	recorder = web.postHttpResponse(
		"/login?redirect=%2Fmatch_play%3Fp1%3Dv1%26p2%3Dv2", "username=admin&password=admin",
	)
	assert.Equal(t, 303, recorder.Code)
	assert.Equal(t, "/match_play?p1=v1&p2=v2", recorder.Header().Get("Location"))
	cookie := recorder.Header().Get("Set-Cookie")
	assert.Contains(t, cookie, "session_token=")

	// Check that hitting the reader-level protected page works now.
	recorder = web.getHttpResponseWithHeaders("/match_play?p1=v1&p2=v2", map[string]string{"Cookie": cookie})
	assert.Equal(t, 200, recorder.Code)
}

func TestLoginSessionExpiry(t *testing.T) {
	web := setupTestWeb(t)
	web.arena.EventSettings.AdminPassword = "admin"

	// A normal login is unchanged: the cookie lasts until the browser is closed, and the session doesn't expire.
	recorder := web.postHttpResponse("/login?redirect=%2Fmatch_play", "username=admin&password=admin")
	assert.Equal(t, 303, recorder.Code)
	assert.NotContains(t, recorder.Header().Get("Set-Cookie"), "Max-Age")
	oldSession := model.UserSession{
		Token: "old-token", Username: adminUser, CreatedAt: time.Now().Add(-teamEStopSessionDuration - time.Hour),
	}
	assert.Nil(t, web.arena.Database.CreateUserSession(&oldSession))
	recorder = web.getHttpResponseWithHeaders("/match_play", map[string]string{"Cookie": sessionTokenCookie + "=old-token"})
	assert.Equal(t, 200, recorder.Code)

	// A login from a team E-stop display survives browser restarts, for a limited time.
	recorder = web.postHttpResponse(
		"/login?redirect=%2Fdisplays%2Fteam_estop%3FdisplayId%3D1%26station%3DR1", "username=admin&password=admin",
	)
	assert.Equal(t, 303, recorder.Code)
	assert.Equal(t, "/displays/team_estop?displayId=1&station=R1", recorder.Header().Get("Location"))
	assert.Contains(t, recorder.Header().Get("Set-Cookie"), "Max-Age=57600")
	cookie, _, _ := strings.Cut(recorder.Header().Get("Set-Cookie"), ";")
	token, _ := strings.CutPrefix(cookie, sessionTokenCookie+"=")
	session, err := web.arena.Database.GetUserSessionByToken(token)
	assert.Nil(t, err)
	if assert.NotNil(t, session) {
		assert.WithinDuration(t, time.Now().Add(teamEStopSessionDuration), session.ExpiresAt, time.Minute)
	}
	recorder = web.getHttpResponseWithHeaders("/match_play", map[string]string{"Cookie": cookie})
	assert.Equal(t, 200, recorder.Code)

	// Once such a session has expired, it is rejected and deleted, even if the cookie is still sent.
	expiredSession := model.UserSession{
		Token:     "expired-token",
		Username:  adminUser,
		CreatedAt: time.Now().Add(-teamEStopSessionDuration - time.Minute),
		ExpiresAt: time.Now().Add(-time.Minute),
	}
	assert.Nil(t, web.arena.Database.CreateUserSession(&expiredSession))
	recorder = web.getHttpResponseWithHeaders(
		"/match_play", map[string]string{"Cookie": sessionTokenCookie + "=expired-token"},
	)
	assert.Equal(t, 307, recorder.Code)
	session, err = web.arena.Database.GetUserSessionByToken("expired-token")
	assert.Nil(t, err)
	assert.Nil(t, session)
}
