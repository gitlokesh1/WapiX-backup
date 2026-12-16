// Copyright (c) 2021 Tulir Asokan
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package whatsmeow

// LOCAL FORK PATCH (88Task, 2026-11-07) — preserve on upstream applies.
//
// WHY THIS FILE EXISTS: upstream's SetStatusMessage (user.go) performs
// ONLY the Mex UpdateTextStatus mutation. On the live account the
// mutation returns success (HTTP 200 end to end) but the new About does
// not persist on the surfaces that read the classic status — including
// whatsmeow's own GetUserInfo (usync) read that our web chat's
// GET /profile relies on. WhatsApp Web does not rely on the Mex call
// alone: reverse-engineered in upstream PR tulir/whatsmeow#1219
// (niklas-simon hooked WA Web in Chrome DevTools), the web client
// first fires the Mex mutation, waits for its success, and then fires
// the legacy "status"-namespace IQ set with the plain text. Upstream
// never shipped the two-step flow: PR #1219 was closed unmerged ~11
// minutes after tulir's own commit 662b01219c ("user: switch
// SetStatusMessage to use new mex query", 2026-08-06) replaced the
// legacy IQ with the Mex call only. This file restores the second
// step as an additional exported method; upstream SetStatusMessage is
// left untouched for other callers.
//
// VERIFICATION (2026-11-07, Y1 audit — supersedes the B2 draft of this
// file, whose apply-time warning is now RESOLVED): the legacy node
// below (Tag "status", no attributes, Content = the plain text string)
// is confirmed verbatim from TWO independent authoritative sources:
//  1. PR #1219's head commit ddd475e0731d089f369e6387713c9af251426ff1,
//     user.go SetStatusMessageEphemeral (fetched in full via the
//     GitHub API — the PR's patch hunks alone cut off before the tag
//     line, which is why the B2 draft had to reconstruct it).
//  2. The removed lines of upstream commit 662b01219c's user.go diff,
//     which show the identical node in the pre-Mex implementation.
// The B2 draft's reconstruction was correct in every field.

import (
	"context"

	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/types"
)

// SetStatusMessageEphemeral updates the current user's status, which is shown in the "About" section in the user profile.
//
// It performs the same two calls WhatsApp Web makes, in the same order:
// first the Mex UpdateTextStatus mutation (mutationUpdateTextStatus)
// with the text, an optional prefix emoji and the ephemeral duration
// in seconds (86400 is what the web client sends for a normal About),
// then — only if the mutation succeeded — the legacy status IQ set
// carrying the plain text, which is the value read back through the
// classic status surfaces (e.g. GetUserInfo/usync).
//
// This is different from the ephemeral status broadcast messages. Use SendMessage to types.StatusBroadcastJID to send
// such messages.
func (cli *Client) SetStatusMessageEphemeral(ctx context.Context, msg string, emoji string, duration uint32) error {
	input := map[string]any{
		"text":                   msg,
		"ephemeral_duration_sec": duration,
	}

	if emoji != "" {
		input["emoji"] = map[string]string{
			"content": emoji,
		}
	}

	variables := map[string]any{
		"input": input,
	}

	_, err := cli.sendMexIQ(ctx, mutationUpdateTextStatus, variables)
	if err != nil {
		return err
	}

	_, err = cli.sendIQ(ctx, infoQuery{
		Namespace: "status",
		Type:      iqSet,
		To:        types.ServerJID,
		Content: []waBinary.Node{{
			Tag:     "status",
			Content: msg,
		}},
	})

	return err
}

// SetStatusMessageTwoStep sets the account's own About (text status)
// with no prefix emoji, using the full two-step flow of
// SetStatusMessageEphemeral. durationSec is the ephemeral duration in
// seconds; WhatsApp Web sends 86400 for a normal About. It is a
// convenience wrapper for callers that previously used SetStatusMessage
// with a plain text and a duration.
func (cli *Client) SetStatusMessageTwoStep(ctx context.Context, text string, durationSec int) error {
	return cli.SetStatusMessageEphemeral(ctx, text, "", uint32(durationSec))
}
