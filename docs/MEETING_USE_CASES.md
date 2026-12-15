# Group video call: use cases (up to 10 people)

Aim: turn the 1:1 video call into a group video call for up to **10 people**, in the phone app and the web app.
Only the logic of a video call. It is **not** the whole Teams app: no chat, no reactions, no recording, no AI.
This file lists what the call does. Nothing here is built yet.

How to read an entry: **What happens** is what the person sees. **Rules** are the details and what happens when
something goes wrong.

Agreed limits: 10 people in one call, zero budget, one small server.

---

## 1. The screen: who is shown and how (the core of this file)

### UC-01 The main screen shows 3 people, then "+N others"
- **What happens:** the main screen has equal-size tiles. It shows at most **3 people**. If more people are in
  the call, the fourth tile is a "**+N others**" tile (for example "+6"). My own picture is a separate small box
  in a corner, not one of the tiles.
- **Rules:** with fewer people, the screen simply shows fewer tiles (see the table in UC-02). Tiles are all the same size
  and lined up in a neat grid, never in different sizes or crooked rows.
- **Plan:** V1

### UC-02 How the tiles are laid out, by number of people
Counting all people in the call, me included. Tiles show the *other* people.

| People in the call | Main screen on a phone (portrait) |
|---|---|
| 2 (1:1) | the other person fills the screen (as today) |
| 3 | 2 tiles, one above the other |
| 4 | 3 tiles (2 above, 1 below, centred), no "+N" tile |
| 5 to 10 | 3 tiles and a "+N others" tile, in a 2 × 2 grid |

- **Rules:** on a wide screen (a computer, or a phone on its side) the same tiles sit in one row or a 2 × 2
  grid, whichever fits. Moving between the cases is smooth, not a jump.
- **Plan:** V1

### UC-03 What a tile shows
- **What happens:** a tile shows, in this order of importance: the person's video (or, if the camera is off, a coloured
  circle with their initials); their name at the bottom; a small crossed-microphone icon when they are muted; a bright
  border while they are speaking (UC-05).
- **Rules:** a person whose camera has just failed or has been switched off turns into the initials circle at once.
  A person who is reconnecting shows "Reconnecting…" on the tile (UC-20).
- **Plan:** V1

### UC-04 Who is placed first (decided: the camera does not matter)
- **What happens:** the three tiles are chosen by these rules, from top to bottom:
  1. The person **I pinned** (UC-06).
  2. The person **speaking now** (UC-05).
  3. Everyone else, in the order they joined.
  The first three of this list fill the three tiles, from the top left. Everyone else goes into "+N".
- **Rules:** whether a camera is on or off does **not** change the order. A person who switches their camera on or off
  stays in the same tile and only changes between video and initials. So tiles never move because of a camera.
- **Plan:** V1

### UC-05 Who is speaking now
- **What happens:** the tile of the person talking gets a bright border and a small moving sound bar. If that person
  is hidden inside "+N", they are **brought up into the three tiles** at once, in place of the visible person who
  spoke longest ago (never the pinned person). The "+N" tile also shows "Sam is speaking" when the speaker cannot
  be brought up.
- **Rules:**
  - A person becomes "the speaker" only after speaking for about half a second, so a cough or a click does not
    count. Muted people are never the speaker.
  - The choice holds for at least 2 seconds, so two people talking over each other do not make tiles flick back
    and forth.
  - A person who stopped talking keeps their place for at least 3 seconds before they may be swapped out.
  - The server works out who is loudest from the audio it already receives, and tells every phone the same
    answer, so everyone agrees on who is speaking.
- **Plan:** V1

### UC-06 Pin a person (for me only)
- **What happens:** I press and hold a tile and choose **Pin**. That person stays on the first tile for me, even when
  others speak or turn their camera off. Pin again (or "Unpin") to go back to the rules in UC-04.
- **Rules:** works only on my screen. One pinned person at a time. If the pinned person leaves, the pin goes away.
- **Plan:** V1

### UC-07 The "+N others" tile
- **What happens:** the tile shows the number of people not shown ("+6"), a few small initials circles of them, and a
  small speaking mark if one of them is talking. Tapping it opens **All people** (UC-08).
- **Rules:** the number goes up and down by itself as people join or leave. If the count drops to 3 or fewer, the tile
  disappears and the people take its place.
- **Plan:** V1

### UC-08 All people (everyone in aligned tiles)
- **What happens:** a screen with **every person** in equal, aligned tiles (2 columns in portrait, 3 or 4 on a wide
  screen), in the same order as UC-04. People who spoke recently get the speaking border here too. A Back button (or
  swipe) returns to the main screen. Tapping a tile here pins that person and goes back.
- **Rules:** if the grid is taller than the screen, it scrolls. Only the tiles on the screen receive video (and
  at the smallest picture size, UC-14); the others receive voice only. My own self view stays on top.
- **Plan:** V1

### UC-09 My own picture (self view)
- **What happens:** a small picture of me in a corner. I can drag it to another corner. It is mirrored for me, like a
  mirror, and not mirrored for others. It can be hidden.
- **Rules:** if my camera is off, it shows my initials. It never counts as one of the three tiles.
- **Plan:** V1 (dragging and hiding can come after)

### UC-10 Someone joins or leaves
- **What happens:** a short line at the top, "Sam joined" or "Sam left", for 2 seconds. The tiles update by
  themselves: a person who joins goes into the order of UC-04, a person who leaves disappears and the next person moves up.
- **Rules:** with more than 5 people there is no sound for joins and leaves, only the line.
- **Plan:** V1

---

## 2. Starting, joining and leaving

### UC-11 Start a group call
- **What happens:** I pick one or more people from my connections (up to 9) and press Call. Each phone rings like a
  normal call. I am in the call at once and see the people appear as they accept.
- **Rules:** people who decline or do not answer in 30 seconds are told "missed", and I see "Sam did not answer". The call
  carries on with whoever accepted. A person who is already busy answers "busy" without ringing.
- **Plan:** V1

### UC-12 Add a person to a running call
- **What happens:** in any call (1:1 or group) I tap "Add person", pick one connection, and their phone rings. When they
  accept they join. A 1:1 call turns into a group call with no break in picture or sound for the first two people.
- **Rules:** a call cannot go over 10: at the limit the button says "The call is full". If the invited person does not
  answer, the call carries on.
- **Plan:** V1 (this is the natural step from what you have today)

### UC-13 Being rung, and the full call
- **What happens:** the phone shows the full-screen incoming call "Call with Sam and 3 others", with Accept and Decline.
  If the call is already full when I accept, I am told "The call is full" and nothing else happens.
- **Rules:** two people accepting for the last place at the same moment: the server decides, one gets in and the other gets
  "full". A phone that is in another call shows "busy" to the caller. A ring stops if the caller cancels it.
- **Plan:** V1

### UC-14 Join a call that is already running
- **What happens:** a person who was rung but did not answer in time, or who left by mistake, sees "Call in progress, join"
  on their home screen as long as the call is running and they were invited.
- **Rules:** a person who joins late sees the current people at once (UC-04 and UC-08 apply immediately).
- **Plan:** V1

### UC-15 Leave the call
- **What happens:** the red button leaves. The others see "Sam left". The call continues for them.
- **Rules:** leaving frees my place and the server's connections at once, so another person can take the place.
- **Plan:** V1

### UC-16 The call ends
- **What happens:** the call ends when the last person leaves, or when only one person is left for 60 seconds. Everyone
  then sees "Call ended".
- **Rules:** a call nobody has joined for 30 seconds is closed. A maximum length (8 hours) with a warning 10 minutes
  before. The server then frees all places.
- **Plan:** V1

### UC-17 Join from a link (decided: yes)
- **What happens:** the host (UC-31) can copy or share a link to the call. Opening it on a phone opens the app, and on a
  computer the web app. The person signs in if needed, sees the check screen (camera and microphone) and joins.
- **Rules:**
  - The link has a long random part nobody can guess. It works for this call only and stops working when the call
    ends.
  - The person must be signed in. A call that is full says "The call is full". A person who was removed by the host
    (UC-32) cannot get in with the link.
  - The host can switch the link off, or make a new link, which kills the old one. Anyone with a working link can
    join, so the host should only share it with people they trust. There is no waiting room in this version (a
    waiting room can be added later).
  - Only the host sees the Share link button.
- **Plan:** V1

---

## 3. My controls during the call

### UC-18 Mute and unmute
- **What happens:** a microphone button. Everyone sees the crossed-microphone icon on my tile.
- **Rules:** while muted nothing is sent at all (not only silenced at the other end). A muted person is never shown as the
  speaker (UC-05).
- **Plan:** V1

### UC-19 Camera on, off and flip
- **What happens:** a camera button turns my camera on or off. On a phone, a Flip button swaps the front and back camera. Everyone
  sees my tile change between video and initials at once. My tile does not move (UC-04).
- **Rules:** a camera taken by another app or unplugged turns itself off with a message. No camera permission: the call
  still works with initials.
- **Plan:** V1

### UC-20 Speaker, earpiece and headset
- **What happens:** a button for Speaker, Phone earpiece, Bluetooth or wired headset. A headset that is connected
  takes over the sound by itself, and going back to the phone happens when it is unplugged.
- **Rules:** this is step 4 of the audio plan. Echo and noise removal stay on (step 3).
- **Plan:** V1

### UC-21 Permissions
- **What happens:** the first call asks for camera and microphone. If refused, the screen explains and offers "Open
  settings". The call can still be joined without them.
- **Plan:** V1

---

## 4. Quality and keeping the call alive (the server side of the same logic)

### UC-22 Picture quality follows the tile
- **What happens:** a person on one of the three main tiles is sent to me at the medium or large picture size. People
  in the All people grid are sent at the small size. People whose tile is not on my screen are sent as **voice only**,
  no video at all. The sounds of all 9 others are always sent.
- **Rules:** the server uses the three sizes your senders already make (small, medium, full) and the fix that moves
  a viewer off a size that is not arriving properly. A person who is nobody's visible tile can lower their own upload.
  When my line is weak, the pictures fall to smaller sizes first, and the voices are protected until last.
- **Plan:** V1, but only after the load test (below) shows what the server can afford.

### UC-23 Weak connection
- **What happens:** a banner "Your connection is poor" and a small signal icon on my tile for others. The app lowers
  picture sizes first, then offers audio only.
- **Rules:** the app never turns off the microphone by itself. It uses the `voice` and `upload estimate` statistics.
- **Plan:** V1

### UC-24 Reconnect and server restart
- **What happens:** a short break is not noticed. A longer one shows "Reconnecting…" on my screen and on my tile for the others. If the
  server restarts (a deploy), everyone is put back in within a few seconds.
- **Rules:** others show a person as "reconnecting" for 30 seconds before they are shown as having left. Long calls
  must renew the media ticket and the login in the background, so nothing drops at the one-hour mark.
- **Plan:** V1

### UC-25 Phone interruptions and the app in the background
- **What happens:** a normal phone call arrives: the call is paused and returns afterwards. If I switch to another app,
  the sound keeps going with a visible notification "In a call" (Mute, Leave) and the picture goes into a floating
  window if the phone allows it. The screen stays awake during the call.
- **Rules:** needs an Android foreground service. On return the microphone and camera go back to how they were.
- **Plan:** V1 for the sound and notification; the floating window later

---

## 5. Rules the server keeps

### UC-26 The limit of 10 and the server's limit
- **What happens:** the 11th person is refused with "The call is full". The server also has a total limit: it has 100
  viewing ports, and a call of N people uses N × (N − 1) of them. A full call of 10 uses 90.
- **Rules:** so on this machine only **one 10-person call** can run at a time, or for example two calls of 6 (30 ports each)
  and a few 1:1 calls. A new call that does not fit says "The server is busy, try again soon", **before** people are
  rung.
- **Plan:** V1

### UC-27 One place per person
- **What happens:** a person cannot be in two calls at the same moment. A second call to them is answered "busy".
- **Rules:** the rule that exists for 1:1 calls covers group calls too, and is decided only by the server.
- **Plan:** V1

### UC-28 Who is allowed in
- **What happens:** only signed-in people who were rung by someone in the call, or who have the working link. Every join,
  leave, removal and end is checked by the server. Media tickets are made only for admitted people and work for one
  call only.
- **Rules:** rate limits on rings and link joins. Nothing secret is written to logs. Host actions (UC-31 to UC-34) are
  checked by the server against who the host is, never trusted from the phone.
- **Plan:** V1

### UC-29 Deleting an account
- **What happens:** refused while the person is in a call (like today). After the call it works, and the person
  disappears from call history lists.
- **Plan:** V1

### UC-30 What you, the operator, can see
- **What happens:** how many calls are running, how many people, how many of the 100 places are used, CPU, and each
  person's quality (loss, picture sizes, delay). No sound or picture is ever stored.
- **Plan:** V1

---

## 6. The host (the person who started the call)

### UC-31 The host
- **What happens:** the person who starts the call is the **host**. A small "Host" label shows next to their name on the
  tile and in All people. In a 1:1 call that grows into a group call, the person who made the first call is the host.
- **Rules:** there is always exactly one host while the call is running. Only the host has the powers in UC-32, UC-33
  and the link buttons in UC-17. Everyone else can do all the other things (add a person, pin, mute, camera, leave).
- **Plan:** V1

### UC-32 Remove a person
- **What happens:** the host presses and holds a tile (or the name in All people), chooses **Remove from call** and
  confirms. The person sees "The host removed you from the call" and is taken to the home screen. The others see
  "Sam was removed".
- **Rules:** the server cuts the person's picture and sound at once. They cannot come back with the link or by ringing
  back. The host can let them in again by using Add person (UC-12), which lifts the block for that person.
- **Plan:** V1

### UC-33 End the call for everyone
- **What happens:** next to the Leave button the host has **End for everyone**. After a confirm, everyone sees "The host
  ended the call" and goes to the home screen.
- **Rules:** the server closes every connection and frees all places at once. The link stops working.
- **Plan:** V1

### UC-34 The host leaves
- **What happens:** when the host presses the red button, they choose "Leave (the call continues)" or "End for
  everyone". If they leave, the host role passes to the person who has been in the call longest, and everyone sees
  "Sam is now the host".
- **Rules:** if the host's connection merely drops, nothing changes during the 30 seconds of reconnecting (UC-24). After
  that the role passes on the same way. If the host's account is removed, the same.
- **Plan:** V1

## 7. Privacy and hard networks

### UC-35 End-to-end encryption
- **What happens:** every call is end-to-end encrypted when everyone in it has the latest app. A closed lock next to the timer
  says "End-to-end encrypted". Tapping it shows a **security code**; people can read it out, and if everyone sees the same code, no
  one is listening in. A person who joined by link shows "not verified".
- **Rules:** the server relays picture and sound but cannot open them; keys are made on the devices. When anyone leaves or is
  removed, a new key is made, so they cannot read anything sent after. The lock is shown only when this app has itself proved
  that it encrypts and has decrypted a frame from everyone. An older app cannot join an encrypted call; it is told why. The server
  still knows who is in a call, when, and when people speak.
- **Plan:** V1 (gate G6a, after groups work; proof first in G0-e)

### UC-36 Joining from a network that blocks UDP
- **What happens:** on a network that blocks the fast connection type (some company, school and hotel networks), the app connects
  over TCP instead. Pictures are smaller, and a notice says "Limited network".
- **Rules:** only a limited number of people (10 at a time) can use this path, so the server is not swamped. Voice keeps priority.
  Later, if real tests show a need, a second way (TURN over HTTPS port 443) can be added for networks that allow only web traffic.
- **Plan:** V1 for TCP (gate G2a); TURN on 443 is optional (gate G7a)

---

## What I took out of the list, on purpose

Not part of a video call's logic, so not planned unless you ask for them: chat, reactions, raise hand, scheduling and
recurring meetings, meeting ID and passcode, waiting room (lobby), roles other than the host, muting others, locking,
attendance report, recording, captions and transcript, AI summaries, translation, breakout rooms, whiteboard, polls,
notes, background blur, spotlight, Do not disturb, keyboard shortcuts, phone dial-in, webinars, and
**screen sharing** (you said not now; when you want it later it costs 9 more of the server's 100 places).

## What this means for what exists today (short)

- **Server calls:** the 1:1 call becomes a call with a list of people, a limit of 10, a host, a block list of removed
  people, a join link, and a busy rule that covers everyone.
- **Media server:** the room limit (now 2) becomes 10; it must count the 100 viewing ports and refuse early.
- **Server also:** work out who is speaking (UC-05), tell every phone the same answer, and send a viewer the right
  picture size or voice only (UC-22).
- **Apps:** a screen of 3 tiles and "+N", the All people grid, the pin, an Add person button, the host buttons (Remove,
  End for everyone, Share link), the join-from-link screen on the phone and on the web, and the foreground service.
- **Measure first:** a load test with fake people, to see what each extra person costs on this machine.

## Your decisions

1. **"+6" is enough.** My own picture stays separate. A call of 10 shows 3 others and "+6".
2. **No automatic camera-on-first.** Order is: pinned, then speaking, then joined first. The camera never moves a tile.
3. **The starter has the power**: remove a person, end for everyone (UC-31 to UC-34).
4. **Join by link: yes** (UC-17).
5. **No screen sharing for now.**

## Defaults I chose (tell me if you disagree)

- Anyone in the call can add a person (UC-12). Only the host can share the link, remove, and end for everyone.
- The host cannot mute others (you did not ask for it).
- A link joins people straight in, with no waiting room, but the host can switch it off or replace it.
- When the host leaves, the person who has been in the call longest becomes the host.
- Calls are end-to-end encrypted by default (1:1 too) when every app in the call supports it; the security code screen is in the first release.
- An encrypted call can be joined by link; link joiners are marked "not verified".
- A TCP path comes first; TURN on port 443 only if real networks show a need.
