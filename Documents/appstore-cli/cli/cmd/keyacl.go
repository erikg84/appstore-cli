package cmd

import (
	"runtime"
	"sort"
)

// Key-file privacy on Windows (MO-16). Go reports a synthetic POSIX mode on
// Windows (0666 for any writable file, 0444 for read-only), so the mode bits say
// nothing about who can read a credential file there. The real answer is the
// file's DACL: it is private when every principal that may read it is the file's
// owner, the user running appctl, SYSTEM or the Administrators group.

// aclEntry is one ACE of a file's DACL, reduced to what the privacy judgment needs.
type aclEntry struct {
	SID   string // string SID, e.g. S-1-5-18
	Name  string // DOMAIN\account when it resolves, else empty
	Type  uint8  // ACE type (0 allowed, 1 denied, others: object/callback variants)
	Flags uint8  // ACE flags (INHERIT_ONLY_ACE = 0x8)
	Mask  uint32 // access mask
}

// keyACL is a file's owner and DACL as read from Windows.
type keyACL struct {
	Owner    string // owner SID
	Self     string // SID of the user running appctl
	NullDACL bool   // no DACL at all: everyone has full access
	Entries  []aclEntry
}

// keyPrivacy is the verdict on a key file's ACL.
type keyPrivacy struct {
	Known   bool     // false when an ACE could not be judged
	Private bool     // only trusted principals can read the file
	Readers []string // other principals that can read it (names, or SIDs when unresolved)
	Note    string   // why Known is false
}

const (
	sidLocalSystem    = "S-1-5-18"
	sidAdministrators = "S-1-5-32-544"

	aceAllowed     = 0x0
	aceDenied      = 0x1
	aceInheritOnly = 0x8

	// Bits that let a principal read the file's contents.
	maskReadData    = 0x00000001 // FILE_READ_DATA
	maskGenericAll  = 0x10000000 // GENERIC_ALL
	maskGenericRead = 0x80000000 // GENERIC_READ
	maskReadAny     = maskReadData | maskGenericAll | maskGenericRead
)

// judgeKeyACL decides whether only the owner, the current user, SYSTEM and
// Administrators can read the file. Deny ACEs are ignored (conservative: a deny
// can only narrow access, so ignoring it never hides a reader). Allow ACE types
// other than the plain one cannot be judged here and make the verdict unknown.
func judgeKeyACL(a keyACL) keyPrivacy {
	if a.NullDACL {
		return keyPrivacy{Known: true, Private: false, Readers: []string{"Everyone (no DACL)"}}
	}
	trusted := map[string]bool{sidLocalSystem: true, sidAdministrators: true}
	if a.Owner != "" {
		trusted[a.Owner] = true
	}
	if a.Self != "" {
		trusted[a.Self] = true
	}
	seen := map[string]bool{}
	var readers []string
	unknown := false
	for _, e := range a.Entries {
		if e.Flags&aceInheritOnly != 0 || e.Type == aceDenied {
			continue
		}
		if e.Type != aceAllowed {
			if e.Mask&maskReadAny != 0 && !trusted[e.SID] {
				unknown = true
			}
			continue
		}
		if e.Mask&maskReadAny == 0 || trusted[e.SID] {
			continue
		}
		who := e.Name
		if who == "" {
			who = e.SID
		}
		if !seen[who] {
			seen[who] = true
			readers = append(readers, who)
		}
	}
	sort.Strings(readers)
	switch {
	case len(readers) > 0:
		return keyPrivacy{Known: true, Private: false, Readers: readers}
	case unknown:
		return keyPrivacy{Known: false, Note: "the DACL has object or callback allow entries that appctl does not judge"}
	}
	return keyPrivacy{Known: true, Private: true}
}

// keyFileACLFn reads a file's owner and DACL (Windows only); a var so tests can fake it.
var keyFileACLFn = readKeyFileACL

// keyFileOS is runtime.GOOS; a var so tests can take the Windows branch on any OS.
var keyFileOS = runtime.GOOS

// windowsKeyPrivacy judges a key file on Windows by its ACL; a read error yields Known=false.
func windowsKeyPrivacy(path string) keyPrivacy {
	a, err := keyFileACLFn(path)
	if err != nil {
		return keyPrivacy{Known: false, Note: "could not read the file's ACL: " + err.Error()}
	}
	return judgeKeyACL(a)
}
