package nfs

import "time"

// ForgetMarksAfter shortens the time for which a create that was told to look again is remembered.
func (s *Server) ForgetMarksAfter(d time.Duration) { s.marks.lasts = d }
