//go:build windows

package cmd

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

// readKeyFileACL reads the owner and DACL of path. It never changes the ACL.
func readKeyFileACL(path string) (keyACL, error) {
	var out keyACL
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return out, err
	}
	if owner, _, err := sd.Owner(); err == nil && owner != nil {
		out.Owner = owner.String()
	}
	if tu, err := windows.GetCurrentProcessToken().GetTokenUser(); err == nil && tu.User.Sid != nil {
		out.Self = tu.User.Sid.String()
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		if err == windows.ERROR_OBJECT_NOT_FOUND {
			out.NullDACL = true
			return out, nil
		}
		return out, err
	}
	if dacl == nil {
		out.NullDACL = true
		return out, nil
	}
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			return out, fmt.Errorf("ACE %d: %w", i, err)
		}
		e := aclEntry{Type: ace.Header.AceType, Flags: ace.Header.AceFlags, Mask: uint32(ace.Mask)}
		// Plain allow/deny ACEs carry the SID at SidStart; object and callback variants
		// have a different layout, so their SID is left empty and judged as unknown.
		if e.Type == aceAllowed || e.Type == aceDenied {
			sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
			e.SID = sid.String()
			if acct, dom, _, err := sid.LookupAccount(""); err == nil {
				e.Name = acct
				if dom != "" {
					e.Name = dom + `\` + acct
				}
			}
		}
		out.Entries = append(out.Entries, e)
	}
	return out, nil
}
