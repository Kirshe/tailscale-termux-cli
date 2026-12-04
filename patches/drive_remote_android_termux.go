// SPDX-License-Identifier: BSD-3-Clause

//go:build android && ts_termux

package drive

// Android's app UID is the filesystem identity. There is no desktop account
// database or user impersonation, even though Go classifies Android as Unix.
func doAllowShareAs() bool { return false }
