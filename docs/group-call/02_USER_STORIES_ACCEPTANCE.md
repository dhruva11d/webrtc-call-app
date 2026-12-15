# 02 User stories and acceptance criteria

One story per use case (`../MEETING_USE_CASES.md`). Each acceptance criterion (`AC`) is written as
**Given / When / Then** so it can become a test with the id in `11_TEST_PLAN.md`. "Phone" means the Android app; "web"
means the browser app; both must pass unless stated.

Words: *N* is the number of people in the call, me included. *Others* is N minus 1.

## Screen logic

**UC-01 / UC-02 / UC-07: three tiles and "+N"**
Story: As a member I want a tidy screen with the three most important people and a count of the rest.
- AC-01-1 Given N is 2, then the other person fills the screen and no tile or "+N" is shown.
- AC-01-2 Given N is 3, then 2 tiles are shown, one above the other, and no "+N".
- AC-01-3 Given N is 4, then 3 tiles are shown and no "+N".
- AC-01-4 Given N is 5 to 10, then 3 tiles and one tile "+(N-4)" are shown in a 2 by 2 grid. For N = 10 it says "+6".
- AC-01-5 Given the count of others falls to 3 or fewer, then the "+N" tile disappears and the person takes its place.
- AC-01-6 My own picture is never one of the tiles.

**UC-03: what a tile shows**
- AC-03-1 Given a person's camera is on, the tile shows their video; given off, a coloured circle with initials.
- AC-03-2 The name is at the bottom; a muted person has the crossed-microphone icon.
- AC-03-3 A speaking person has a bright border; a reconnecting person shows "Reconnecting...".
- AC-03-4 Given a camera stops (unplugged), the tile becomes initials within 2 seconds.

**UC-04: who is placed first**
- AC-04-1 Given nobody is pinned and nobody speaks, the three tiles are the first three people to have joined.
- AC-04-2 Given I pinned Sam, Sam is on the first tile whoever speaks.
- AC-04-3 Given a person's camera goes on or off, no tile moves.
- AC-04-4 The layout function gives the same answer in the phone and the web for every vector in `testdata/layout_vectors.json`.

**UC-05: who is speaking**
- AC-05-1 Given a hidden person starts speaking and keeps going for 0.5 s, they appear in the three tiles within 1 s, replacing the visible, unpinned person who spoke longest ago.
- AC-05-2 Given two people talk over each other, the main speaker does not change more often than once in 2 s.
- AC-05-3 Given a person is muted, they are never named the speaker.
- AC-05-4 Given a person stopped talking less than 3 s ago, they are not swapped out.
- AC-05-5 Given the speaker cannot be shown, the "+N" tile shows "Sam is speaking".
- AC-05-6 All phones and browsers in the call get the same speaker within 500 ms of each other.

**UC-06: pin**
- AC-06-1 Pin works on press and hold (phone) or right click (web); a second action unpins.
- AC-06-2 Pinning affects only my screen. One pin at a time. A pinned person who leaves is unpinned.

**UC-08: All people**
- AC-08-1 Tapping "+N" opens a screen with every other person in equal aligned tiles (2 columns portrait; 3 or 4 wide), in the order of UC-04.
- AC-08-2 Back returns to the main screen; tapping a tile pins that person and returns.
- AC-08-3 Only tiles on the screen receive video, at the small size; the others receive voice only.

**UC-09 / UC-10: self view, joins and leaves**
- AC-09-1 My picture is mirrored for me and not for others; it can be dragged and hidden.
- AC-10-1 Given someone joins or leaves, a line shows for 2 s; with more than 5 people there is no sound.

## Starting, joining, leaving

**UC-11: start a group call**
- AC-11-1 Given I choose 2 to 9 connections, each phone rings and I am in the call at once.
- AC-11-2 Given choosing exactly 1, a normal 1:1 call starts (unchanged behaviour).
- AC-11-3 Given a person declines or does not answer in 45 s, I see "Sam did not answer" and the call continues with the others.
- AC-11-4 Given a person is in another call, they answer busy without ringing, and I see "Sam is busy".
- AC-11-5 Given I choose someone who is not my connection, the server refuses with `not_connected` (nothing reveals if they exist).

**UC-12: add a person**
- AC-12-1 Given any person in a call taps Add person and picks a connection, that person rings.
- AC-12-2 Given a 1:1 call becomes a group call, the picture and sound of the first two people do not break (no reconnect, measured: no gap over 1 s).
- AC-12-3 Given N is 10 (or 10 with ringing people), the button says "The call is full" and no ring is sent.
- AC-12-4 Given the added person was removed by the host, the add lifts the block.

**UC-13 / UC-14: being rung, joining a running call**
- AC-13-1 The ring shows "Call with Sam and 3 others" with Accept and Decline.
- AC-13-2 Given two people accept for the last place at once, exactly one joins; the other is told "The call is full".
- AC-13-3 Given a ring was cancelled, the ringing stops on that phone.
- AC-14-1 Given I was invited but did not answer, "Call in progress, join" shows on my home screen while the call runs.

**UC-15 / UC-16: leaving and the end**
- AC-15-1 Given I leave, the others see "Sam left" and the call goes on; my seat and server connections are freed within 2 s.
- AC-16-1 Given the last person leaves, the call ends; given one person stays alone for 60 s, it ends; given nobody has joined 30 s after the start, it ends.
- AC-16-2 At 8 hours there is a warning 10 minutes before, then the call ends.

**UC-17: join by link**
- AC-17-1 Given a signed-in person opens a working link and the call is not full, they reach the check screen, then join.
- AC-17-2 Given the host switches the link off or makes a new one, the old link is refused (`link_invalid`) within 1 s.
- AC-17-3 Given the person was removed, the link is refused (`removed`).
- AC-17-4 Given the call is full, the link says "The call is full".
- AC-17-5 Only the host can see or use the Share link button; a non-host request is refused `not_host`.
- AC-17-6 A wrong link token is refused after the same time as a right one (no timing difference that reveals it).

## My controls

**UC-18 / UC-19: mute and camera**
- AC-18-1 Given I mute, no audio packet leaves my phone; others see the icon within 1 s.
- AC-19-1 Given I turn my camera off or on, others see the tile change within 1 s and my tile does not move.
- AC-19-2 Given camera permission is refused, I join with initials and everything else works.

**UC-20 / UC-21: audio route and permissions**
- AC-20-1 Given a Bluetooth or wired headset connects, the sound moves to it by itself; on unplug it returns to the speaker.
- AC-21-1 A refused permission shows the explanation and "Open settings"; the call can still be joined.

## Quality and keeping the call alive

**UC-22: picture size follows the tile**
- AC-22-1 Given a person is on a main tile and my line is good, I receive their medium or large layer.
- AC-22-2 Given a person is not on my screen, I receive no video for them, only voice.
- AC-22-3 Given my estimate falls, pictures drop to smaller layers first; a voice is never dropped while any picture is still sent.
- AC-22-4 Given nobody needs a layer, the sender stops sending it (uplink falls to what is needed).

**UC-23 / UC-24 / UC-25: weak line, reconnect, interruptions**
- AC-23-1 Given my line is poor, a banner shows and others see a signal icon; the microphone is never turned off by the app.
- AC-24-1 Given my connection breaks for under 5 s, nothing visible happens to the others.
- AC-24-2 Given it breaks longer, others see "Reconnecting..." on my tile for up to 30 s, then "Sam left".
- AC-24-3 Given the server restarts, every person is back in the call within 20 s with no action.
- AC-24-4 Given a call lasts over 1 hour, nobody is dropped when a ticket or a login token expires.
- AC-25-1 Given a normal phone call arrives, my call pauses and returns afterwards with the camera and microphone as before.
- AC-25-2 Given I switch to another app, the sound continues and a notification "In a call" with Mute and Leave is shown.

## Rules the server keeps

**UC-26 / UC-27 / UC-28 / UC-29 / UC-30**
- AC-26-1 The 11th person is refused with `call_full`.
- AC-26-2 Given the server cannot carry another call (server cap), a new call is refused with `server_busy` before anyone rings.
- AC-27-1 Given I am in a call, a second call or invite to me ends as busy.
- AC-28-1 A person not invited and without a working link cannot get a media ticket.
- AC-28-2 Every host action from a non-host is refused `not_host` and changes nothing.
- AC-29-1 Deleting an account while in a call is refused `in_call`.
- AC-30-1 Given the operator reads the metrics and logs, they show counts, states and quality numbers, and never media, tokens, join links or push tokens.

## The host

**UC-31 to UC-34**
- AC-31-1 The person who started the call is host; the tile and the All people list show "Host".
- AC-32-1 Given the host removes Sam, Sam's media stops within 1 s and Sam sees "The host removed you"; Sam cannot return by link or ring.
- AC-33-1 Given the host ends for everyone, every person sees "The host ended the call" and the server frees all seats.
- AC-34-1 Given the host leaves, the person present longest becomes host and everyone sees "Sam is now the host".
- AC-34-2 Given the host merely disconnects, nothing changes for 30 s; after that the role passes on.
- AC-34-3 There is exactly one host at all times while the call is running (checked by a test that runs random joins, leaves and drops).

## Compatibility (not a use case, but required: FR-33, FR-34)
- AC-C-1 An old APK can make and receive a 1:1 call on the new server, with the same messages as today.
- AC-C-2 Given I invite a person whose app is too old, the invite is refused `update_required` and the call is unaffected.

## Privacy and hard networks

**UC-35 End-to-end encryption**
- AC-35-1 Given a call with end-to-end encryption on, everything the server sends, stores and logs in a scripted call holds no call key and no readable picture or sound.
- AC-35-2 Given a person accepts an encrypted call, they see and hear the others within 4 s, and their app never sends a frame before it has the key.
- AC-35-3 Given a person leaves, is removed or is dropped, a new key is made, and that person cannot decrypt anything sent after it.
- AC-35-4 The lock is shown only after this app has turned on frame encryption and decrypted a frame from every person; a server flag alone never shows a lock.
- AC-35-5 Given a person's security key differs from the one first seen, the lock shows "unverified" and the app says "Sam's security key changed".
- AC-35-6 The security code is the same on every device in the call.
- AC-35-7 Given an app without the capability tries to join an encrypted call, it is refused with `e2ee_required`, and the call is unaffected.
- AC-35-8 Given a frame cannot be decrypted, the tile shows "Can't decrypt" after 2 s and the call goes on.

**UC-36 Joining from a network that blocks UDP**
- AC-36-1 Given outgoing UDP is blocked, the call connects over TCP within 8 s and shows "Limited network: pictures are smaller".
- AC-36-2 Given `MAX_TCP_PEERS` people already use the TCP path, the next person is refused with a clear message and nobody else is affected.
- AC-36-3 (optional, G7a) Given only HTTPS on port 443 is allowed, the call connects through TURN over TLS.
