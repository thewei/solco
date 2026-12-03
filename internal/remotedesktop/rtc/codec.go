package rtc

/**
 * [INPUT]: an SDP offer or answer (text)
 * [OUTPUT]: H264Profiles (the profile-level-id values an SDP names), highFmtpFor (the High fmtp line this offer lets us use)
 * [POS]: Codec choice for the screen track: Baseline always, High only when the phone's own offer lists it
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */

import "strings"

const (
	fmtpHead = "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id="
	// Pion compares only the profile and constraint bytes of profile-level-id (the level may differ, RFC 6184 8.2.2), so
	// one line per profile is enough. The level here is 5.1, the 1440p tier's need; the encoder writes its own in the SPS.
	highConstrainedFmtp = fmtpHead + "640c33"
	highFmtp            = fmtpHead + "640033"
)

// H264Profiles lists the H.264 profile-level-id values an SDP names ("42e01f,640c1f"), in order and without
// repeats: profile codes only, no address. It is how a log says whether a phone could take High.
func H264Profiles(sdp string) string { return strings.Join(profileIDs(sdp), ",") }

func profileIDs(sdp string) []string {
	var ids []string
	seen := map[string]bool{}
	for _, line := range strings.Split(sdp, "\n") {
		if !strings.HasPrefix(line, "a=fmtp:") || !strings.Contains(line, "packetization-mode=1") {
			continue
		}
		_, after, ok := strings.Cut(line, "profile-level-id=")
		if !ok {
			continue
		}
		id := strings.ToLower(strings.TrimSpace(strings.SplitN(after, ";", 2)[0]))
		if id != "" && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	return ids
}

// highFmtpFor is the High fmtp line this offer lets the Mac answer with ("" = the phone did not offer High with
// packetization-mode 1, so the stream stays Baseline). Constrained High (640c) is preferred over plain High (6400).
func highFmtpFor(offerSDP string) string {
	line := ""
	for _, id := range profileIDs(offerSDP) {
		switch {
		case strings.HasPrefix(id, "640c"):
			return highConstrainedFmtp
		case strings.HasPrefix(id, "6400"):
			line = highFmtp
		}
	}
	return line
}
