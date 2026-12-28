package macproc

import "bytes"

// envOf is what names are set to among words, each ended by a NUL. The
// environment comes after the command line, so the last word wins.
func envOf(words []byte, names []string) map[string]string {
	var out map[string]string
	for w := range bytes.SplitSeq(words, []byte{0}) {
		for _, name := range names {
			if len(w) > len(name) && w[len(name)] == '=' && string(w[:len(name)]) == name {
				if out == nil {
					out = map[string]string{}
				}
				out[name] = string(w[len(name)+1:])
			}
		}
	}
	return out
}
