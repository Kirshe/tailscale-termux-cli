// SPDX-License-Identifier: BSD-3-Clause

//go:build android && ts_termux && !ts_omit_drive

package main

import "tailscale.com/drive/driveimpl"

func init() {
	// The hook invokes the factory after all package initializers have run.
	newDriveFileSystemForRemote = driveimpl.NewTermuxFileSystemForRemote
}
