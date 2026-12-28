package macproc

import "bytes"

// Env is what the environment variables names were set to when process pid
// started, for those that were; nil when it can't be read (gone, or another
// user's).
func Env(pid int, names ...string) map[string]string {
	if !loaded() {
		return nil
	}
	env, _ := within(longest, func() map[string]string {
		r := argRooms.Get().(*room)
		defer argRooms.Put(r)
		raw := r.args(int32(pid))
		if len(raw) < 4 {
			return nil
		}
		// The count of words, the program's path, then the words and the
		// environment (see words). A program that set its title left NULs
		// where its words were, so they aren't counted.
		raw = raw[4:]
		i := bytes.IndexByte(raw, 0)
		if i < 0 {
			return nil
		}
		return envOf(raw[i:], names)
	})
	return env
}
