//go:build darwin && cgo

package notifier

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework Foundation -framework AppKit -framework UserNotifications

#import <AppKit/AppKit.h>
#import <UserNotifications/UserNotifications.h>
#include <stdio.h>
#include <stdlib.h>
#include <unistd.h>

extern char *fbAsk(char *page, int stay); // ask_darwin.go

enum { FBPost = 1, FBAuthorize = 2, FBLaunched = 3 };

static int fbMode;
static int fbResult = 1;
static BOOL fbStopped;
static BOOL fbClicked;
static char fbErr[512];
static NSString *fbTitle, *fbBody, *fbURL, *fbID;

static NSString *fbStr(const char *s) {
	NSString *v = s ? [NSString stringWithUTF8String:s] : nil;
	return v ? v : @"";
}

static void fbSetErr(NSError *e) {
	snprintf(fbErr, sizeof fbErr, "%s", e ? [[e localizedDescription] UTF8String] : "unknown error");
}

// fbStop ends [NSApp run] with code (the first call wins).
static void fbStop(int code) {
	dispatch_async(dispatch_get_main_queue(), ^{
		if (fbStopped) return;
		fbStopped = YES;
		fbResult = code;
		[NSApp stop:nil];
		NSEvent *ev = [NSEvent otherEventWithType:NSEventTypeApplicationDefined location:NSZeroPoint
			modifierFlags:0 timestamp:0 windowNumber:0 context:nil subtype:0 data1:0 data2:0];
		[NSApp postEvent:ev atStart:YES];
	});
}

static void fbAfter(double seconds, dispatch_block_t b) {
	dispatch_after(dispatch_time(DISPATCH_TIME_NOW, (int64_t)(seconds * NSEC_PER_SEC)), dispatch_get_main_queue(), b);
}

// fbDashboard is s as a URL if it is the local dashboard, else nil: http,
// host exactly 127.0.0.1, localhost or ::1, and a port; or https and a
// lowercase name under .localhost; no user info (as DashboardURL in app.go,
// whose test runs both).
static NSURL *fbDashboard(id s) {
	if (![s isKindOfClass:[NSString class]]) return nil;
	NSURL *u = [NSURL URLWithString:s];
	if (!u || [u user] != nil || [u password] != nil) return nil;
	NSString *scheme = [[u scheme] lowercaseString];
	NSString *host = [u host];
	NSNumber *port = [u port];
	if (!host || (port != nil && ([port intValue] <= 0 || [port intValue] > 65535))) return nil;
	if ([scheme isEqualToString:@"http"]) {
		BOOL local = [host isEqualToString:@"127.0.0.1"] || [host isEqualToString:@"localhost"] || [host isEqualToString:@"::1"];
		return local && port != nil ? u : nil;
	}
	if ([scheme isEqualToString:@"https"]) {
		NSString *re = @"^([a-z0-9]([a-z0-9-]*[a-z0-9])?\\.)+localhost$";
		NSRange r = [host rangeOfString:re options:NSRegularExpressionSearch];
		return r.location == 0 && r.length == [host length] ? u : nil;
	}
	return nil;
}

static int fbIsDashboard(const char *s) {
	@autoreleasepool { return fbDashboard(fbStr(s)) != nil; }
}

// fbScript brings the tab at %2$@ of the browser %1$@ to the front, and says
// whether there is one. Browsers made from Chromium share their words for it.
static NSString *fbScript(NSString *app) {
	NSSet *chromium = [NSSet setWithObjects:@"com.google.chrome", @"com.google.chrome.beta", @"com.google.chrome.dev", @"com.google.chrome.canary",
		@"org.chromium.chromium", @"com.brave.browser", @"com.microsoft.edgemac", @"com.vivaldi.vivaldi", nil];
	if ([chromium containsObject:[app lowercaseString]]) {
		return @"tell application id \"%1$@\"\n"
			"repeat with w in windows\n"
			"set i to 0\n"
			"repeat with u in (get URL of tabs of w)\n"
			"set i to i + 1\n"
			"if (u as text) is \"%2$@\" then\n"
			"set active tab index of w to i\n"
			"if minimized of w then set minimized of w to false\n"
			"set index of w to 1\n"
			"activate\n"
			"return 1\n"
			"end if\n"
			"end repeat\n"
			"end repeat\n"
			"return 0\n"
			"end tell";
	}
	if ([[app lowercaseString] isEqualToString:@"com.apple.safari"]) {
		return @"tell application id \"%1$@\"\n"
			"repeat with w in windows\n"
			"repeat with t in tabs of w\n"
			"if URL of t is \"%2$@\" then\n"
			"set current tab of w to t\n"
			"if miniaturized of w then set miniaturized of w to false\n"
			"set index of w to 1\n"
			"activate\n"
			"return 1\n"
			"end if\n"
			"end repeat\n"
			"end repeat\n"
			"return 0\n"
			"end tell";
	}
	return nil;
}

// fbScriptFor is app's script for the tab at url, for the test; NULL when it
// has none.
static char *fbScriptFor(const char *app, const char *url) {
	@autoreleasepool {
		NSString *script = fbScript(fbStr(app));
		return script ? strdup([[NSString stringWithFormat:script, fbStr(app), fbStr(url)] UTF8String]) : NULL;
	}
}

// fbFront brings the tab at u to the front: 1 done, 0 there is none, -1 the
// browser cannot be asked, or the user said no to that. macOS asks them the
// first time, and this waits for the answer.
static int fbFront(NSString *app, NSURL *u) {
	NSString *address = [u absoluteString];
	if ([address rangeOfCharacterFromSet:[NSCharacterSet characterSetWithCharactersInString:@"\"\\\n\r"]].location != NSNotFound) return -1;
	NSDictionary *failed = nil;
	NSAppleEventDescriptor *r = [[[NSAppleScript alloc] initWithSource:[NSString stringWithFormat:fbScript(app), app, address]] executeAndReturnError:&failed];
	return r ? ([r int32Value] == 1 ? 1 : 0) : -1;
}

// fbOpen shows s, only if it is the local dashboard: in the tab that shows it
// already, in one that the user is not busy in, else in a new one. stay takes
// any tab of the dashboard, as it is.
static void fbOpen(id s, BOOL stay) {
	NSURL *u = fbDashboard(s);
	if (!u) return;
	NSURL *where = [[NSWorkspace sharedWorkspace] URLForApplicationToOpenURL:u];
	NSString *app = where ? [[NSBundle bundleWithURL:where] bundleIdentifier] : nil;
	if (app && fbScript(app) && [[NSRunningApplication runningApplicationsWithBundleIdentifier:app] count] > 0) {
		int r = fbFront(app, u);
		if (r == 1) return;
		if (r == 0) {
			char *at = fbAsk((char *)[[u absoluteString] UTF8String], stay);
			NSURL *tab = at ? fbDashboard(fbStr(at)) : nil;
			free(at);
			// The tab has said yes, and is on its way to the page.
			for (int i = 0; tab && i < 10; i++) {
				if ((r = fbFront(app, tab)) == 1) return;
				if (r < 0) break;
				usleep(100000);
			}
		}
	}
	[[NSWorkspace sharedWorkspace] openURL:u];
}

static void fbAdd(void) {
	UNMutableNotificationContent *c = [UNMutableNotificationContent new];
	c.title = fbTitle;
	if (fbBody.length) c.body = fbBody;
	if (fbURL.length) c.userInfo = @{@"url": fbURL};
	NSString *ident = fbID.length ? fbID : [[NSUUID UUID] UUIDString];
	UNNotificationRequest *req = [UNNotificationRequest requestWithIdentifier:ident content:c trigger:nil];
	[[UNUserNotificationCenter currentNotificationCenter] addNotificationRequest:req withCompletionHandler:^(NSError *e) {
		if (e) { fbSetErr(e); fbStop(1); } else { fbStop(0); }
	}];
}

// fbPost posts only when allowed: it never asks (authorize does).
static void fbPost(void) {
	[[UNUserNotificationCenter currentNotificationCenter] getNotificationSettingsWithCompletionHandler:^(UNNotificationSettings *s) {
		switch (s.authorizationStatus) {
		case UNAuthorizationStatusDenied: fbStop(3); break;
		case UNAuthorizationStatusNotDetermined: fbStop(4); break;
		default: fbAdd();
		}
	}];
	fbAfter(20, ^{ snprintf(fbErr, sizeof fbErr, "timed out"); fbStop(1); });
}

static void fbAuthorize(void) {
	[[UNUserNotificationCenter currentNotificationCenter]
		requestAuthorizationWithOptions:(UNAuthorizationOptionAlert | UNAuthorizationOptionSound)
		completionHandler:^(BOOL granted, NSError *e) {
			// Once the user said no, or the prompt went away unanswered,
			// macOS does not ask again: the request fails as not allowed.
			if (e && [e.domain isEqualToString:UNErrorDomain] && e.code == UNErrorCodeNotificationsNotAllowed) { fbStop(3); return; }
			if (e) { fbSetErr(e); fbStop(1); return; }
			fbStop(granted ? 0 : 3);
		}];
}

@interface FBDelegate : NSObject <NSApplicationDelegate, UNUserNotificationCenterDelegate>
@end

@implementation FBDelegate
// The delegate must be set before launching finishes, or a click that
// started the app is not delivered.
- (void)applicationWillFinishLaunching:(NSNotification *)n {
	[UNUserNotificationCenter currentNotificationCenter].delegate = self;
}

- (void)applicationDidFinishLaunching:(NSNotification *)n {
	switch (fbMode) {
	case FBPost: fbPost(); break;
	case FBAuthorize: fbAuthorize(); break;
	default: {
		// Started by macOS for a click (delivered right after launch), or by
		// hand from Spotlight or Finder: then open the dashboard.
		NSNumber *isDefault = n.userInfo[NSApplicationLaunchIsDefaultLaunchKey];
		BOOL byHand = isDefault != nil && [isDefault boolValue];
		fbAfter(1.5, ^{
			if (fbClicked) return;
			if (byHand) {
				fbOpen([[NSBundle mainBundle] objectForInfoDictionaryKey:@"FerryboxDashboardURL"], YES);
				fbStop(0);
			}
		});
		fbAfter(10, ^{ fbStop(0); });
	}
	}
}

- (void)userNotificationCenter:(UNUserNotificationCenter *)c didReceiveNotificationResponse:(UNNotificationResponse *)r
		withCompletionHandler:(void (^)(void))done {
	fbClicked = YES;
	if ([r.actionIdentifier isEqualToString:UNNotificationDefaultActionIdentifier]) {
		fbOpen(r.notification.request.content.userInfo[@"url"], NO);
	}
	done();
	if (fbMode == FBLaunched) fbAfter(0.5, ^{ fbStop(0); });
}

- (void)userNotificationCenter:(UNUserNotificationCenter *)c willPresentNotification:(UNNotification *)n
		withCompletionHandler:(void (^)(UNNotificationPresentationOptions))done {
	done(UNNotificationPresentationOptionBanner | UNNotificationPresentationOptionList);
}
@end

static FBDelegate *fbDelegate;

static int fbRun(int mode, const char *title, const char *body, const char *url, const char *ident) {
	@autoreleasepool {
		fbMode = mode;
		fbTitle = fbStr(title);
		fbBody = fbStr(body);
		fbURL = fbStr(url);
		fbID = fbStr(ident);
		[NSApplication sharedApplication];
		fbDelegate = [FBDelegate new];
		[NSApp setDelegate:fbDelegate];
		[NSApp run];
		return fbResult;
	}
}

static const char *fbError(void) { return fbErr; }
*/
import "C"

import (
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"unsafe"
)

// AppKit must run on the main thread: in the bundle's process, keep main
// (and so Main) on it.
func init() {
	if exe, err := os.Executable(); err == nil && InBundle(exe) {
		runtime.LockOSThread()
	}
}

// hasApp says whether this binary can be the app.
const hasApp = true

// opensOnClick is the click handler's own check of a URL (fbDashboard), for
// the test that it agrees with DashboardURL.
func opensOnClick(s string) bool {
	c := C.CString(s)
	defer C.free(unsafe.Pointer(c))
	return C.fbIsDashboard(c) != 0
}

// scriptFor is the script that shows a tab of a browser, "" when there is none.
func scriptFor(app, url string) string {
	a, u := C.CString(app), C.CString(url)
	defer C.free(unsafe.Pointer(a))
	defer C.free(unsafe.Pointer(u))
	s := C.fbScriptFor(a, u)
	defer C.free(unsafe.Pointer(s))
	return C.GoString(s)
}

func post(req Request, stderr io.Writer) int {
	return runApp(C.FBPost, req, stderr)
}

func authorize(stderr io.Writer) int { return runApp(C.FBAuthorize, Request{}, stderr) }

func launched(stderr io.Writer) int { return runApp(C.FBLaunched, Request{}, stderr) }

func runApp(mode C.int, req Request, stderr io.Writer) int {
	cs := make([]*C.char, 0, 4)
	str := func(s string) *C.char {
		c := C.CString(strings.ReplaceAll(s, "\x00", " "))
		cs = append(cs, c)
		return c
	}
	defer func() {
		for _, c := range cs {
			C.free(unsafe.Pointer(c))
		}
	}()
	code := int(C.fbRun(mode, str(req.Title), str(req.Body), str(req.URL), str(req.ID)))
	if code == ExitError {
		fmt.Fprintln(stderr, "notifier:", C.GoString(C.fbError()))
	}
	return code
}
