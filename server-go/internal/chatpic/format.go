package chatpic

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"hash/crc32"
	"io"
	"slices"
)

type format int

const (
	isPNG format = iota + 1
	isJPEG
	isWebP
)

const (
	pngHead   = "\x89PNG\r\n\x1a\n"
	iccHead   = "ICC_PROFILE\x00"
	iccMost   = 1 << 20
	iccInPart = 65535 - 2 - len(iccHead) - 2
)

// kindOf goes by a file's first bytes; 0 for what isn't opened here.
func kindOf(raw []byte) format {
	switch {
	case len(raw) > 26 && string(raw[:8]) == pngHead:
		return isPNG
	case len(raw) > 4 && raw[0] == 0xff && raw[1] == 0xd8:
		return isJPEG
	case len(raw) > 30 && string(raw[:4]) == "RIFF" && string(raw[8:12]) == "WEBP":
		return isWebP
	}
	return 0
}

// look says what kind of picture raw is, with its colour profile (a Mac's
// screenshot is in its display's colours, and turns pale without it) and
// the bytes each of its pixels takes to open. Those are 0 for what must go
// as it is: a moving one (this would keep its first frame only), one whose
// colours are told another way, or anything else.
func look(raw []byte) (kind format, icc []byte, each int) {
	ok := false
	switch kind = kindOf(raw); kind {
	case isPNG:
		each = 4
		if raw[24] == 16 {
			each = 8
		}
		icc, ok = lookPNG(raw)
	case isJPEG:
		var progressive bool
		each = 3
		if icc, progressive = lookJPEG(raw); progressive {
			each = 15 // every coefficient is held until the last scan
		}
		ok = true
	case isWebP:
		each = 4
		icc, ok = lookWebP(raw)
	}
	if !ok {
		return 0, nil, 0
	}
	return kind, icc, each
}

func lookPNG(raw []byte) (icc []byte, ok bool) {
	for i := 8; i+12 <= len(raw); {
		n := int(binary.BigEndian.Uint32(raw[i:]))
		if n < 0 || n > len(raw)-i-12 {
			return nil, false
		}
		data := raw[i+8 : i+8+n]
		switch string(raw[i+4 : i+8]) {
		case "acTL":
			return nil, false
		case "cICP": // 1, 13: sRGB, said twice
			if len(data) < 2 || data[0] != 1 || data[1] != 13 {
				return nil, false
			}
		case "iCCP":
			if z := bytes.IndexByte(data, 0); z >= 0 && z+2 <= len(data) {
				if r, err := zlib.NewReader(bytes.NewReader(data[z+2:])); err == nil {
					if p, err := io.ReadAll(io.LimitReader(r, iccMost+1)); err == nil && len(p) <= iccMost {
						icc = rgbOnly(p)
					}
				}
			}
		case "IDAT":
			return icc, true
		}
		i += 12 + n
	}
	return nil, false
}

func lookWebP(raw []byte) (icc []byte, ok bool) {
	for i := 12; i+8 <= len(raw); {
		n := int(binary.LittleEndian.Uint32(raw[i+4:]))
		if n < 0 || n > len(raw)-i-8 {
			break
		}
		switch string(raw[i : i+4]) {
		case "ANIM", "ANMF":
			return nil, false
		case "ICCP":
			if n <= iccMost {
				icc = rgbOnly(raw[i+8 : i+8+n])
			}
		case "VP8 ", "VP8L":
			return icc, true
		}
		i += 8 + n + n&1
	}
	return icc, true
}

// lookJPEG puts the profile's parts together, nil when one is missing.
func lookJPEG(raw []byte) (icc []byte, progressive bool) {
	parts := map[byte][]byte{}
	count := 0
	for i := 2; i+4 <= len(raw); {
		if raw[i] != 0xff {
			break
		}
		marker := raw[i+1]
		if marker == 0xff {
			i++
			continue
		}
		if marker == 0xda || marker == 0xd9 {
			break
		}
		if marker == 0xc2 {
			progressive = true
		}
		n := int(binary.BigEndian.Uint16(raw[i+2:]))
		if n < 2 || i+2+n > len(raw) {
			break
		}
		seg := raw[i+4 : i+2+n]
		if marker == 0xe2 && len(seg) > len(iccHead)+2 && string(seg[:len(iccHead)]) == iccHead {
			parts[seg[len(iccHead)]] = seg[len(iccHead)+2:]
			count = int(seg[len(iccHead)+1])
		}
		i += 2 + n
	}
	for k := 1; k <= count; k++ {
		p := parts[byte(k)]
		if p == nil || len(icc)+len(p) > iccMost {
			return nil, progressive
		}
		icc = append(icc, p...)
	}
	return rgbOnly(icc), progressive
}

// rgbOnly drops a profile for grey or ink: the copy is always in RGB.
func rgbOnly(icc []byte) []byte {
	if len(icc) < 128 || string(icc[16:20]) != "RGB " {
		return nil
	}
	return icc
}

// withProfile puts icc into an encoded picture; body as it is without one.
func withProfile(body []byte, kind string, icc []byte) []byte {
	if len(icc) == 0 {
		return body
	}
	if kind == kindPNG {
		var data bytes.Buffer
		data.WriteString("iCCPicc\x00\x00")
		z := zlib.NewWriter(&data)
		z.Write(icc)
		z.Close()
		b := data.Bytes()
		chunk := binary.BigEndian.AppendUint32(nil, uint32(len(b)-4))
		chunk = append(chunk, b...)
		chunk = binary.BigEndian.AppendUint32(chunk, crc32.ChecksumIEEE(b))
		const afterIHDR = 8 + 12 + 13
		return slices.Insert(body, afterIHDR, chunk...)
	}
	var segs []byte
	count := (len(icc) + iccInPart - 1) / iccInPart
	for k := range count {
		p := icc[k*iccInPart : min(len(icc), (k+1)*iccInPart)]
		segs = append(segs, 0xff, 0xe2)
		segs = binary.BigEndian.AppendUint16(segs, uint16(2+len(iccHead)+2+len(p)))
		segs = append(append(segs, iccHead...), byte(k+1), byte(count))
		segs = append(segs, p...)
	}
	return slices.Insert(body, 2, segs...)
}
