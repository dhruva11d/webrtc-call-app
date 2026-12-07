package h264

// SPSInfo is what the SFU needs from a sequence parameter set: the coded
// picture size and the profile the encoder really used. The SDP profile-level-id
// is only an offer, so this is the ground truth for what is being sent.
type SPSInfo struct {
	Width, Height int
	Profile       int
	Level         int
}

// ParseSPS finds the SPS in an RTP payload (a single NAL or the first SPS inside
// a STAP-A) and decodes it. ok is false when there is no SPS or it is truncated.
func ParseSPS(payload []byte) (info SPSInfo, ok bool) {
	nal := findSPS(payload)
	if len(nal) < 4 {
		return SPSInfo{}, false
	}
	r := bitReader{b: unescape(nal[1:])}
	defer func() {
		if recover() != nil {
			info, ok = SPSInfo{}, false
		}
	}()

	info.Profile = int(r.bits(8))
	r.bits(8)
	info.Level = int(r.bits(8))
	r.ue()

	chroma := 1
	switch info.Profile {
	case 100, 110, 122, 244, 44, 83, 86, 118, 128, 138, 139, 134, 135:
		chroma = int(r.ue())
		if chroma == 3 {
			r.bits(1)
		}
		r.ue()
		r.ue()
		r.bits(1)
		if r.bits(1) == 1 {
			lists := 8
			if chroma == 3 {
				lists = 12
			}
			for i := 0; i < lists; i++ {
				if r.bits(1) == 1 {
					skipScalingList(&r, map[bool]int{true: 16, false: 64}[i < 6])
				}
			}
		}
	}

	r.ue()
	switch r.ue() {
	case 0:
		r.ue()
	case 1:
		r.bits(1)
		r.se()
		r.se()
		for n := r.ue(); n > 0; n-- {
			r.se()
		}
	}
	r.ue()
	r.bits(1)
	widthMbs := int(r.ue()) + 1
	heightMapUnits := int(r.ue()) + 1
	frameMbsOnly := int(r.bits(1))
	if frameMbsOnly == 0 {
		r.bits(1)
	}
	r.bits(1)

	cropX, cropY := 1, 2-frameMbsOnly
	if chroma == 1 || chroma == 2 {
		cropX = 2
	}
	if chroma == 1 {
		cropY *= 2
	}
	w := widthMbs * 16
	h := heightMapUnits * 16 * (2 - frameMbsOnly)
	if r.bits(1) == 1 {
		left, right, top, bottom := int(r.ue()), int(r.ue()), int(r.ue()), int(r.ue())
		w -= (left + right) * cropX
		h -= (top + bottom) * cropY
	}
	if w <= 0 || h <= 0 {
		return SPSInfo{}, false
	}
	info.Width, info.Height = w, h
	return info, true
}

func findSPS(payload []byte) []byte {
	if len(payload) == 0 {
		return nil
	}
	switch payload[0] & 0x1F {
	case nalSPS:
		return payload
	case nalSTAPA:
		for i := 1; i+2 <= len(payload); {
			size := int(payload[i])<<8 | int(payload[i+1])
			i += 2
			if size == 0 || i+size > len(payload) {
				return nil
			}
			if payload[i]&0x1F == nalSPS {
				return payload[i : i+size]
			}
			i += size
		}
	}
	return nil
}

// unescape removes the emulation prevention byte (00 00 03 -> 00 00).
func unescape(b []byte) []byte {
	out := make([]byte, 0, len(b))
	zeros := 0
	for _, c := range b {
		if zeros >= 2 && c == 3 {
			zeros = 0
			continue
		}
		out = append(out, c)
		if c == 0 {
			zeros++
		} else {
			zeros = 0
		}
	}
	return out
}

func skipScalingList(r *bitReader, size int) {
	last, next := 8, 8
	for j := 0; j < size; j++ {
		if next != 0 {
			next = (last + int(r.se()) + 256) % 256
		}
		if next != 0 {
			last = next
		}
	}
}

// bitReader panics on overrun; ParseSPS turns that into ok=false.
type bitReader struct {
	b   []byte
	pos int
}

func (r *bitReader) bits(n int) uint32 {
	var v uint32
	for i := 0; i < n; i++ {
		byteIdx := r.pos >> 3
		if byteIdx >= len(r.b) {
			panic("sps truncated")
		}
		v = v<<1 | uint32(r.b[byteIdx]>>(7-uint(r.pos&7))&1)
		r.pos++
	}
	return v
}

func (r *bitReader) ue() uint32 {
	zeros := 0
	for r.bits(1) == 0 {
		zeros++
		if zeros > 31 {
			panic("bad exp-golomb")
		}
	}
	if zeros == 0 {
		return 0
	}
	return 1<<uint(zeros) - 1 + r.bits(zeros)
}

func (r *bitReader) se() int32 {
	k := r.ue()
	if k&1 == 1 {
		return int32((k + 1) / 2)
	}
	return -int32(k / 2)
}
