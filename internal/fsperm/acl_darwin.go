//go:build darwin && cgo

package fsperm

/*
#include <sys/types.h>
#include <sys/acl.h>
#include <errno.h>

// fb_has_acl: 1 if fd has an extended ACL with at least one entry, 0 if
// not, -1 (errno set) on error.
static int fb_has_acl(int fd) {
	errno = 0;
	acl_t acl = acl_get_fd_np(fd, ACL_TYPE_EXTENDED);
	if (acl == NULL) {
		return errno == ENOENT ? 0 : -1;
	}
	acl_entry_t entry;
	int has = acl_get_entry(acl, ACL_FIRST_ENTRY, &entry) == 0;
	acl_free(acl);
	return has;
}

// fb_strip_acl sets an empty extended ACL on fd.
static int fb_strip_acl(int fd) {
	acl_t acl = acl_init(0);
	if (acl == NULL) {
		return -1;
	}
	int r = acl_set_fd_np(fd, acl, ACL_TYPE_EXTENDED);
	acl_free(acl);
	return r;
}
*/
import "C"

import (
	"fmt"
	"os"
)

// hasACL reports whether f has a macOS extended ACL: entries there can give
// other users access that the mode bits do not show.
func hasACL(f *os.File) (bool, error) {
	r, err := C.fb_has_acl(C.int(f.Fd()))
	if r < 0 {
		return false, fmt.Errorf("reading the ACL: %v", err)
	}
	return r == 1, nil
}

func stripACL(f *os.File) error {
	if r, err := C.fb_strip_acl(C.int(f.Fd())); r != 0 {
		return err
	}
	return nil
}
