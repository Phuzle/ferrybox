//go:build darwin && cgo

package store

/*
#cgo LDFLAGS: -framework CoreFoundation -framework Security
#include <CoreFoundation/CoreFoundation.h>
#include <Security/Security.h>
#include <stdlib.h>
#include <string.h>

static CFStringRef fb_str(const char *s) {
	return CFStringCreateWithCString(NULL, s, kCFStringEncodingUTF8);
}

// fb_query is the search for ferrybox's generic password items: one item
// when account is set, all of the service's items when it is NULL. It returns
// NULL when CoreFoundation cannot allocate.
static CFMutableDictionaryRef fb_query(const char *service, const char *account) {
	CFMutableDictionaryRef q = CFDictionaryCreateMutable(NULL, 0,
		&kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
	if (q == NULL) {
		return NULL;
	}
	CFDictionarySetValue(q, kSecClass, kSecClassGenericPassword);
	CFStringRef s = fb_str(service);
	if (s == NULL) {
		CFRelease(q);
		return NULL;
	}
	CFDictionarySetValue(q, kSecAttrService, s);
	CFRelease(s);
	if (account != NULL) {
		CFStringRef a = fb_str(account);
		if (a == NULL) {
			CFRelease(q);
			return NULL;
		}
		CFDictionarySetValue(q, kSecAttrAccount, a);
		CFRelease(a);
	}
	return q;
}

// fb_add adds a new item and never touches an existing one. An item that
// already exists may have been made by another program under its own access
// rules, so that it can read whatever is written into it; SecItemAdd then
// fails with errSecDuplicateItem, which the caller reports. The new item gets
// the default access rules: only the program that created it (this build of
// ferrybox) may read it without asking.
//
// The CFData points at the caller's buffer (no copy), which the caller wipes.
static OSStatus fb_add(const char *service, const char *account, const char *label,
                       const UInt8 *data, CFIndex n) {
	CFDataRef d = CFDataCreateWithBytesNoCopy(NULL, data, n, kCFAllocatorNull);
	if (d == NULL) {
		return errSecAllocate;
	}
	CFMutableDictionaryRef q = fb_query(service, account);
	CFStringRef l = fb_str(label);
	if (q == NULL || l == NULL) {
		if (q != NULL) CFRelease(q);
		if (l != NULL) CFRelease(l);
		CFRelease(d);
		return errSecAllocate;
	}
	CFDictionarySetValue(q, kSecAttrLabel, l);
	CFDictionarySetValue(q, kSecValueData, d);
	OSStatus st = SecItemAdd(q, NULL);
	CFRelease(l);
	CFRelease(q);
	CFRelease(d);
	return st;
}

// fb_get copies the item's data into malloc'd memory the caller wipes and frees.
static OSStatus fb_get(const char *service, const char *account, UInt8 **out, CFIndex *n) {
	*out = NULL;
	*n = 0;
	CFMutableDictionaryRef q = fb_query(service, account);
	if (q == NULL) {
		return errSecAllocate;
	}
	CFDictionarySetValue(q, kSecReturnData, kCFBooleanTrue);
	CFDictionarySetValue(q, kSecMatchLimit, kSecMatchLimitOne);
	CFTypeRef res = NULL;
	OSStatus st = SecItemCopyMatching(q, &res);
	CFRelease(q);
	if (st != errSecSuccess) {
		return st;
	}
	if (res == NULL || CFGetTypeID(res) != CFDataGetTypeID()) {
		if (res != NULL) CFRelease(res);
		return errSecDecode;
	}
	*n = CFDataGetLength((CFDataRef)res);
	*out = malloc(*n > 0 ? *n : 1);
	if (*out == NULL) {
		CFRelease(res);
		return errSecAllocate;
	}
	memcpy(*out, CFDataGetBytePtr((CFDataRef)res), *n);
	// The Security framework's CFData is released without being wiped:
	// CoreFoundation offers no way to clear an immutable CFData. Only the
	// caller's copy can be wiped.
	CFRelease(res);
	return errSecSuccess;
}

static OSStatus fb_delete(const char *service, const char *account) {
	CFMutableDictionaryRef q = fb_query(service, account);
	if (q == NULL) {
		return errSecAllocate;
	}
	OSStatus st = SecItemDelete(q);
	CFRelease(q);
	return st;
}

// fb_list writes the accounts of all the service's items, each followed by a
// NUL, into malloc'd memory the caller frees. Reading attributes never shows
// a Keychain prompt.
static OSStatus fb_list(const char *service, char **out, CFIndex *n) {
	*out = NULL;
	*n = 0;
	CFMutableDictionaryRef q = fb_query(service, NULL);
	if (q == NULL) {
		return errSecAllocate;
	}
	CFDictionarySetValue(q, kSecReturnAttributes, kCFBooleanTrue);
	CFDictionarySetValue(q, kSecMatchLimit, kSecMatchLimitAll);
	CFTypeRef res = NULL;
	OSStatus st = SecItemCopyMatching(q, &res);
	CFRelease(q);
	if (st == errSecItemNotFound) {
		return errSecSuccess;
	}
	if (st != errSecSuccess) {
		return st;
	}
	if (res == NULL || CFGetTypeID(res) != CFArrayGetTypeID()) {
		if (res != NULL) CFRelease(res);
		return errSecDecode;
	}
	CFArrayRef items = (CFArrayRef)res;
	CFIndex count = CFArrayGetCount(items), cap = 1;
	for (CFIndex i = 0; i < count; i++) {
		CFDictionaryRef item = CFArrayGetValueAtIndex(items, i);
		CFStringRef a = CFDictionaryGetValue(item, kSecAttrAccount);
		if (a != NULL && CFGetTypeID(a) == CFStringGetTypeID()) {
			cap += CFStringGetMaximumSizeForEncoding(CFStringGetLength(a), kCFStringEncodingUTF8) + 1;
		}
	}
	char *buf = malloc(cap);
	if (buf == NULL) {
		CFRelease(res);
		return errSecAllocate;
	}
	CFIndex used = 0;
	for (CFIndex i = 0; i < count; i++) {
		CFDictionaryRef item = CFArrayGetValueAtIndex(items, i);
		CFStringRef a = CFDictionaryGetValue(item, kSecAttrAccount);
		if (a != NULL && CFGetTypeID(a) == CFStringGetTypeID() &&
		    CFStringGetCString(a, buf + used, cap - used, kCFStringEncodingUTF8)) {
			used += strlen(buf + used) + 1;
		}
	}
	CFRelease(res);
	*out = buf;
	*n = used;
	return errSecSuccess;
}

// fb_message writes the Security framework's text for st into buf.
static void fb_message(OSStatus st, char *buf, CFIndex size) {
	buf[0] = 0;
	CFStringRef m = SecCopyErrorMessageString(st, NULL);
	if (m != NULL) {
		CFStringGetCString(m, buf, size, kCFStringEncodingUTF8);
		CFRelease(m);
	}
}
*/
import "C"

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"unsafe"
)

// Keychain stores secrets as generic password items in the user's default
// (login) keychain: service Service, account = the id, label "ferrybox: <id>".
//
// It uses the file-based login keychain, not the data protection keychain:
// that one needs a keychain-access-groups entitlement, which an ad-hoc signed
// build cannot have (plan, section 8a). The cost is the one 8a describes: after
// an upgrade macOS may ask again whether ferrybox may use an item.
type Keychain struct {
	service string
}

// keychainBuilt reports whether this build has the Keychain backend.
const keychainBuilt = true

// NewKeychain returns the Keychain store for service; "" means Service.
func NewKeychain(service string) (Store, error) {
	if service == "" {
		service = Service
	}
	return &Keychain{service: service}, nil
}

// Put implements Store. It only ever adds an item: if one exists under id,
// even one ferrybox did not create, it fails with ErrExists and writes nothing.
func (s *Keychain) Put(id string, secret []byte) error {
	if err := checkPut(id, secret); err != nil {
		return err
	}
	svc, acct, label := C.CString(s.service), C.CString(id), C.CString("ferrybox: "+id)
	defer C.free(unsafe.Pointer(svc))
	defer C.free(unsafe.Pointer(acct))
	defer C.free(unsafe.Pointer(label))
	// The item's CFData points at this C buffer without copying it, and the
	// buffer is wiped once SecItemAdd returns. Copies the Security framework
	// makes inside its own call are out of ferrybox's reach.
	n := len(secret)
	data := C.malloc(C.size_t(max(n, 1)))
	defer func() {
		C.memset(data, 0, C.size_t(max(n, 1)))
		C.free(data)
	}()
	copy(unsafe.Slice((*byte)(data), max(n, 1)), secret)
	st := C.fb_add(svc, acct, label, (*C.UInt8)(data), C.CFIndex(n))
	return s.err("put", id, st)
}

// Get implements Store. It may show a Keychain prompt if this build of
// ferrybox did not create the item.
func (s *Keychain) Get(id string) ([]byte, error) {
	if err := checkID(id); err != nil {
		return nil, err
	}
	svc, acct := C.CString(s.service), C.CString(id)
	defer C.free(unsafe.Pointer(svc))
	defer C.free(unsafe.Pointer(acct))
	var out *C.UInt8
	var n C.CFIndex
	st := C.fb_get(svc, acct, &out, &n)
	if err := s.err("get", id, st); err != nil {
		return nil, err
	}
	defer func() {
		C.memset(unsafe.Pointer(out), 0, C.size_t(max(n, 1)))
		C.free(unsafe.Pointer(out))
	}()
	return C.GoBytes(unsafe.Pointer(out), C.int(n)), nil
}

// Delete implements Store.
func (s *Keychain) Delete(id string) error {
	if err := checkID(id); err != nil {
		return err
	}
	svc, acct := C.CString(s.service), C.CString(id)
	defer C.free(unsafe.Pointer(svc))
	defer C.free(unsafe.Pointer(acct))
	return s.err("delete", id, C.fb_delete(svc, acct))
}

// List implements Store. Items of the service whose account is not a valid
// id (made by another tool) are skipped.
func (s *Keychain) List() ([]string, error) {
	svc := C.CString(s.service)
	defer C.free(unsafe.Pointer(svc))
	var out *C.char
	var n C.CFIndex
	if err := s.err("list", "", C.fb_list(svc, &out, &n)); err != nil {
		return nil, err
	}
	defer C.free(unsafe.Pointer(out))
	raw := C.GoBytes(unsafe.Pointer(out), C.int(n))
	ids := []string{}
	for a := range bytes.SplitSeq(raw, []byte{0}) {
		if id := string(a); ValidID(id) && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids, nil
}

// Backend implements Store.
func (s *Keychain) Backend() string { return "keychain" }

// Encrypted implements Store: the Keychain encrypts items at rest.
func (s *Keychain) Encrypted() bool { return true }

func (s *Keychain) err(op, id string, st C.OSStatus) error {
	var kind error
	switch st {
	case C.errSecSuccess:
		return nil
	case C.errSecItemNotFound:
		return fmt.Errorf("%w: %s", ErrNotFound, id)
	case C.errSecDuplicateItem:
		return fmt.Errorf("%w: keychain: an item for %s (service %s) already exists; another program may have "+
			"created it. ferrybox never writes into an item it did not create: check it in Keychain Access, delete "+
			"it if it is not ferrybox's, and try again", ErrExists, id, s.service)
	case C.errSecUserCanceled, C.errSecAuthFailed:
		kind = ErrDenied
	case C.errSecNotAvailable, C.errSecNoSuchKeychain, C.errSecInteractionNotAllowed, C.errSecMissingEntitlement:
		kind = ErrUnavailable
	}
	var buf [256]C.char
	C.fb_message(st, &buf[0], C.CFIndex(len(buf)))
	msg := fmt.Sprintf("keychain %s %s: %s (OSStatus %d)", op, id, C.GoString(&buf[0]), int(st))
	if kind != nil {
		return fmt.Errorf("%w: %s", kind, msg)
	}
	return errors.New(msg)
}
