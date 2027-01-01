// Package bookmark keeps access to a folder that the user has chosen. The Mac
// App Store version runs in a sandbox, which forgets that choice when the app
// quits, unless it is stored as a bookmark.
package bookmark

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework Foundation
#include <stdlib.h>
#import <Foundation/Foundation.h>

static char *message(NSError *e) {
	return strdup(e.localizedDescription.UTF8String ?: "unknown error");
}

static char *pd_create(const char *path, void **data, int *size) {
	@autoreleasepool {
		NSURL *url = [NSURL fileURLWithFileSystemRepresentation:path isDirectory:YES relativeToURL:nil];
		NSError *err = nil;
		NSData *d = [url bookmarkDataWithOptions:NSURLBookmarkCreationWithSecurityScope
			includingResourceValuesForKeys:nil relativeToURL:nil error:&err];
		if (!d) return message(err);
		*size = (int)d.length;
		*data = malloc(d.length);
		memcpy(*data, d.bytes, d.length);
		return NULL;
	}
}

static char *pd_open(const void *data, int size, char **path) {
	@autoreleasepool {
		NSError *err = nil;
		BOOL stale = NO;
		NSURL *url = [NSURL URLByResolvingBookmarkData:[NSData dataWithBytes:data length:size]
			options:NSURLBookmarkResolutionWithSecurityScope | NSURLBookmarkResolutionWithoutUI
			relativeToURL:nil bookmarkDataIsStale:&stale error:&err];
		if (!url) return message(err);
		if (![url startAccessingSecurityScopedResource]) return strdup("access was refused");
		// Access lasts until the app quits, so it is never stopped.
		*path = strdup(url.fileSystemRepresentation);
		return NULL;
	}
}
*/
import "C"

import (
	"errors"
	"unsafe"
)

// InSandbox reports whether the app runs in the App Store sandbox. macOS sets
// this variable while the app starts, which is too late for os.Getenv.
func InSandbox() bool {
	name := C.CString("APP_SANDBOX_CONTAINER_ID")
	defer C.free(unsafe.Pointer(name))
	return C.getenv(name) != nil
}

// Create returns a bookmark for a folder that the app may access now.
func Create(path string) ([]byte, error) {
	cPath := C.CString(path)
	defer C.free(unsafe.Pointer(cPath))
	var data unsafe.Pointer
	var size C.int
	if err := toError(C.pd_create(cPath, &data, &size)); err != nil {
		return nil, err
	}
	defer C.free(data)
	return C.GoBytes(data, size), nil
}

// Open regains access to a bookmarked folder until the app quits. It returns
// where the folder is now, as it may have been moved or renamed.
func Open(bookmark []byte) (string, error) {
	if len(bookmark) == 0 {
		return "", errors.New("empty bookmark")
	}
	var path *C.char
	if err := toError(C.pd_open(unsafe.Pointer(&bookmark[0]), C.int(len(bookmark)), &path)); err != nil {
		return "", err
	}
	defer C.free(unsafe.Pointer(path))
	return C.GoString(path), nil
}

func toError(message *C.char) error {
	if message == nil {
		return nil
	}
	defer C.free(unsafe.Pointer(message))
	return errors.New(C.GoString(message))
}
