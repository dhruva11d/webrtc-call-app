# 09 UX specification

What the person sees and touches. The behaviour behind every screen is in `07`; the words are in `08` section 8.
Wireframes are sketches of layout and order, not of colour. Colours, fonts and spacing come from the existing app
theme (`ui/theme`). "Phone" is portrait unless it says otherwise.

## 1. Screen map
```
 Home --Call--> Pick people --Call--> GroupCallScreen <--tap "+N"--> AllPeopleScreen
   |                                    |  ^                              |
   |--ring / "Call in progress"---> PreCallScreen --Join--> (same)        +--tap tile = pin, back
   |--link-------------------------> JoinLinkScreen --> PreCallScreen
   (GroupCallScreen) --Add person--> AddPersonSheet ; --long press tile--> TileMenu ; --Leave--> LeaveSheet (host)
```

## 2. The main screen, by number of people (UC-01, UC-02)
N is everybody including me. My own picture is the small box (`[me]`), never a tile.

```
 N = 2  (as today)        N = 3                 N = 4                   N = 5 to 10
+----------------+   +----------------+   +----------------+   +----------------+
| Dhruva  0:42   |   | Dhruva  0:42   |   | Dhruva  0:42   |   | Dhruva  0:42   |
|           [me] |   |           [me] |   |           [me] |   |           [me] |
|                |   |+--------------+|   |+------++------+|   |+------++------+|
|     SAM        |   ||     SAM      ||   ||  SAM ||  PRIYA||   ||  SAM ||  PRIYA||
|   (full)       |   |+--------------+|   |+------++------+|   |+------++------+|
|                |   |+--------------+|   |+------------+  |   |+------++------+|
|                |   ||    PRIYA     ||   ||   ARJUN    |  |   ||ARJUN ||  +6   ||
|                |   |+--------------+|   |+------------+  |   |+------++------+|
| (mic)(cam)(+)(X)|  | (mic)(cam)(+)(X)|  | (mic)(cam)(+)(X)|  | (mic)(cam)(+)(X)|
+----------------+   +----------------+   +----------------+   +----------------+
```
- Tiles are equal in size within a screen and aligned to a grid. N = 4: two above, one below, centred.
- The "+N" tile is the 4th cell of the 2 by 2 and says "+(N - 4)": for N = 10 it says "+6".
- A tile fills its cell with the picture cut to fit (no stretching); the face stays centred.
- Tile order is the layout engine's `visible` order: top left, top right, bottom left (`07` section 4).
- Bottom bar: mute, camera, flip (phone only), add person, audio route, leave. The host also has `...` with Share
  link and End for everyone.

**Wide screens (computer, phone on its side).** The three tiles sit in one row with the "+N" tile as a fourth cell;
below 700 px wide the 2 by 2 is used. All people uses 3 columns (up to 4 when wide).

## 3. A tile (UC-03)
```
+----------------------+      Camera on:  the video
|  [Host]       [muted]|      Camera off: a coloured circle with initials (colour from a hash of the id)
|                      |      Border:     2 dp bright while the person is speaking (also announced by text)
|        video         |      Name:       bottom left, one line, ends with ... if long
|                      |      Badges:     "Host" top left; crossed microphone top right
| Sam                  |      Reconnecting: picture dimmed and the words "Reconnecting..."
+----------------------+      Weak line:  a small signal icon next to the name
```
- A tile does not move when a camera changes (FR-03); only its content changes, with a 200 ms crossfade.
- When the layout engine swaps a hidden speaker in, the new tile fades in (200 ms) in the replaced person's place.
  With "reduce motion" on, it is instant.

## 4. The "+N" tile (UC-07)
```
+----------------------+
|   +6                 |   big number
|  (A)(B)(C)(D)        |   up to 4 small initials circles of the hidden people
|  Sam is speaking     |   only when the speaker is hidden and could not be brought up
+----------------------+   tap: open All people
```
If one of the hidden people is speaking, their circle has the speaking border.

## 5. All people (UC-08)
```
+--------------------------+
| <  All people (10)  [me] |
| +--------++--------+     |   2 columns on a phone (portrait), 3 or 4 on wide screens
| |  SAM   ||  PRIYA |     |   Same order as the main screen; equal, aligned tiles
| +--------++--------+     |   Speaking border works here too
| | ARJUN  ||  MEERA |     |   Tap a tile: pin that person and go back
| +--------++--------+     |   Scrolls if the grid is taller than the screen
| | ...    ||  ...   |     |   Only tiles on screen get video (small size); others show initials
+--------------------------+
| (mic)(cam)(+)(X)          |   the same bottom bar
+--------------------------+
```

## 6. Own picture (UC-09)
96 x 128 dp (phone), starts top right, can be dragged and snaps to the four corners, can be hidden with a tap on its
small "x" and shown again from the bar. Mirrored for me only. Camera off shows my initials.

## 7. Pre-call screen (UC-17, UC-21)
```
+--------------------------+
|  Join Sam's call (4 of 10)|   from the link preview or the ring
|  +--------------------+  |
|  |  my camera preview |  |   initials if no camera or permission refused
|  +--------------------+  |
|  mic level ||||||||      |   moves when I speak
|  [camera on] [mic on]    |
|  Speaker: Phone speaker v|   (earpiece / speaker / headset)
|  [        Join now      ]|
+--------------------------+
```
If a permission is refused: a line explains why it is needed and an "Open settings" button; Join stays enabled.

## 8. Menus and sheets
| Element | How it opens | Content |
|---|---|---|
| Tile menu | long press (phone), right click or `...` on hover (web) | Pin / Unpin; for the host also Remove from call |
| Add person sheet | bottom bar `+` | my connections with checkboxes, those in the call greyed, "Call" button; shows "The call is full" at 10 |
| Share link | host `...` | Copy link, Share, New link, Turn off the link |
| Leave | red button | for a member: leave at once; for the host: a sheet with "Leave (call continues)" and "End for everyone" |
| Confirm remove | Remove | "Remove Sam from the call? They cannot rejoin unless you add them." Remove / Cancel |
| Incoming ring | push or socket | full screen "Call with Sam and 3 others", Accept, Decline (same as 1:1) |
| Join link screen | App Link or the web `/join` | "Sam's call, 4 of 10", Join; or "This link no longer works" / "The call is full" |

## 9. States and messages
| Situation | What is shown |
|---|---|
| Someone joins or leaves | a line at the top for 2 s: "Sam joined", "Sam left" |
| Host changes | "Sam is now the host" |
| I am removed | a screen: "The host removed you from the call" with OK |
| The host ended the call | "The host ended the call" |
| The call ended | "Call ended" with the length |
| My connection is poor | a banner "Your connection is poor" and what the app did (smaller pictures, audio only) |
| I am reconnecting | "Reconnecting..." over the whole screen; the call returns by itself |
| Someone is reconnecting | their tile dimmed with "Reconnecting..." |
| Call full / server busy | the messages in `08` section 8, on the sheet that asked |
| Missed invite | "Sam did not answer" for 3 s |
| Mute with the host's wish | nothing special: the host cannot mute others in this version |
| 10 minutes before the 8-hour end | "This call ends in 10 minutes" |

## 10. Audio feedback
No sound for joins and leaves when more than 5 people are in (UC-10). A short tone for them with 5 or fewer. The
speaker border has no sound. The incoming ring and the call-ended tone are as for 1:1 calls.

## 11. Copy (all the words, so they can be translated and tested)
"Call", "Add person", "Mute", "Unmute", "Camera on", "Camera off", "Flip", "Speaker", "Leave", "Leave (call continues)",
"End for everyone", "Pin", "Unpin", "Remove from call", "Share link", "New link", "Turn off the link", "All people",
"+N others", "Sam is speaking", "Join now", "Open settings", "Reconnecting...", "Your connection is poor",
"The call is full", "Call in progress, join", plus the error words in `08` section 8.

## 12. Accessibility and input
- Every control has a spoken label; a tile reads "Sam, speaking, muted, camera off, host".
- The speaker is shown by a border **and** by text for screen readers.
- Touch targets at least 48 dp. Press and hold also has a visible `...` alternative on the tile for people who
  cannot long-press.
- Web keyboard: Tab through tiles and bar; Enter on a tile opens its menu; M mute; V camera; Escape closes All
  people and sheets.
- "Reduce motion" removes the crossfade and the border animation.

## 13. What a designer or tester needs to check
1. Every AC in `02` can be done with only the controls drawn here.
2. N = 2, 3, 4, 5, 10 look as drawn, and the tiles are the same size inside a screen.
3. Long names, right-to-left names and a name with emoji do not break a tile.
4. A person with no camera and a person with a camera look equally important (no tile moves for the camera).
5. The screen is usable one-handed on a 6-inch phone (bottom bar reachable).

## 14. Additions: the lock, the security code, the limited-network notice (ADR 22 and 23)

**The lock** sits next to the call timer and is tappable.
| State | Icon and words | When |
|---|---|---|
| `securing` | open lock, "Securing..." | joined, key not yet arrived or no decrypted frame from everyone yet |
| `encrypted` | closed lock, "End-to-end encrypted" | this app proved encryption and decrypted a frame from every person |
| `unverified` | closed lock with a dot, "Encrypted, not verified" | someone joined by link, or a person's security key changed |
| `cannot_decrypt` | warning, "Can't decrypt Sam" (also on Sam's tile) | a frame has failed to decrypt for 2 s |
| `none` | no icon; in call info "Not end-to-end encrypted: the server can see this call" | the call is not encrypted (old app, flag off) |

**Call info and the security code** (tap the lock):
```
+--------------------------+
| <  Call security         |
| End-to-end encrypted     |
| Security code            |
|   4821  0377  9154       |
|   2260  8813  0426       |
| Read this out. If everyone |
| sees the same code, no one |
| is listening in.         |
| Sam, Priya, Arjun ...    |
|  (Joined by link: not verified)
+--------------------------+
```
**Key changed:** a notice "Sam's security key changed. The call is still encrypted, but check the code with Sam." with
"Check code" and "Continue".

**Limited network:** a banner "Limited network: pictures are smaller" while the path is TCP or relay; the stats panel shows the path.

**Joining refused:** "Sam needs to update the app to join an encrypted call" (`e2ee_required`).

**Copy added:** "Securing...", "End-to-end encrypted", "Encrypted, not verified", "Can't decrypt", "Call security", "Security code",
"Check code", "Continue", "Limited network: pictures are smaller", "Not end-to-end encrypted: the server can see this call".

**Accessibility:** the lock state and the code are read by screen readers; the code is shown in groups of four digits; the state
never depends on colour alone.
