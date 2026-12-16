// Copyright (c) 2021 Tulir Asokan
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package whatsmeow

// LOCAL FORK PATCH (88Task, 2026-11-07) — preserve on upstream applies.
//
// Upstream whatsmeow has no exported way to set the account's OWN profile
// picture: the only picture-write IQ in the library is inside SetGroupPhoto
// (group.go), and the generic IQ sender (sendIQ/infoQuery in request.go) is
// unexported, so no external package can reach it. This file adds the
// missing method inside the module, mirroring SetGroupPhoto exactly — the
// w:profile:picture set IQ is identical, only the target differs (the user
// whose picture is being set instead of a group). Other WhatsApp libraries
// do the same: Baileys' updateProfilePicture(jid, content) is a single call
// used for both own-account and group pictures, addressed by target JID.

import (
	"context"
	"errors"
	"fmt"

	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/types"
)

// SetProfilePicture updates the profile picture of the given user on
// WhatsApp. An empty jid sets the picture of the client's own account.
// The picture should be a JPEG photo, other formats may be rejected with
// ErrInvalidImageFormat. The bytes can be nil to remove the picture.
// Returns the new picture ID.
func (cli *Client) SetProfilePicture(ctx context.Context, jid types.JID, picture []byte) (string, error) {
	if jid.IsEmpty() {
		if cli == nil || cli.Store == nil || cli.Store.ID == nil {
			return "", ErrNotLoggedIn
		}
		jid = cli.Store.ID.ToNonAD()
	}
	var content any
	if picture != nil {
		content = []waBinary.Node{{
			Tag:     "picture",
			Attrs:   waBinary.Attrs{"type": "image"},
			Content: picture,
		}}
	}
	resp, err := cli.sendIQ(ctx, infoQuery{
		Namespace: "w:profile:picture",
		Type:      iqSet,
		To:        types.ServerJID,
		Target:    jid,
		Content:   content,
	})
	if errors.Is(err, ErrIQNotAcceptable) {
		return "", wrapIQError(ErrInvalidImageFormat, err)
	} else if err != nil {
		return "", err
	}
	if picture == nil {
		return "remove", nil
	}
	pictureID, ok := resp.GetChildByTag("picture").Attrs["id"].(string)
	if !ok {
		return "", fmt.Errorf("didn't find picture ID in response")
	}
	return pictureID, nil
}
