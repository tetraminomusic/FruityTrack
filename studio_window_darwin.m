//go:build darwin && cgo

#import <AppKit/AppKit.h>
#import <ApplicationServices/ApplicationServices.h>
#include <string.h>

static NSString *windowAttribute(AXUIElementRef window, CFStringRef attribute) {
    CFTypeRef value = NULL;
    if (AXUIElementCopyAttributeValue(window, attribute, &value) != kAXErrorSuccess || value == NULL) {
        return nil;
    }
    NSString *result = nil;
    if (CFGetTypeID(value) == CFStringGetTypeID()) {
        result = [[(NSString *)value copy] autorelease];
    } else if (CFGetTypeID(value) == CFURLGetTypeID()) {
        result = [[[(NSURL *)value absoluteString] copy] autorelease];
    }
    CFRelease(value);
    return result;
}

char *ftStudioWindows(void) {
    @autoreleasepool {
        NSMutableArray *result = [NSMutableArray array];
        CFArrayRef list = CGWindowListCopyWindowInfo(kCGWindowListExcludeDesktopElements, kCGNullWindowID);
        BOOL trusted = AXIsProcessTrusted();
        for (NSRunningApplication *app in [[NSWorkspace sharedWorkspace] runningApplications]) {
            if (![app.bundleIdentifier isEqualToString:@"com.image-line.flstudio"]) continue;
            pid_t pid = app.processIdentifier;
            NSString *title = nil;
            NSString *document = nil;
            if (trusted) {
                AXUIElementRef element = AXUIElementCreateApplication(pid);
                AXUIElementSetMessagingTimeout(element, 0.3);
                CFTypeRef window = NULL;
                AXError status = AXUIElementCopyAttributeValue(element, kAXFocusedWindowAttribute, &window);
                if (status != kAXErrorSuccess) {
                    status = AXUIElementCopyAttributeValue(element, kAXMainWindowAttribute, &window);
                }
                if (status == kAXErrorSuccess && window != NULL) {
                    title = windowAttribute((AXUIElementRef)window, kAXTitleAttribute);
                    document = windowAttribute((AXUIElementRef)window, kAXDocumentAttribute);
                    CFRelease(window);
                }
                CFRelease(element);
            }
            if (title.length == 0) {
                for (NSDictionary *info in (NSArray *)list) {
                    if ([info[(NSString *)kCGWindowOwnerPID] intValue] != pid ||
                        [info[(NSString *)kCGWindowLayer] intValue] != 0) continue;
                    NSString *label = info[(NSString *)kCGWindowName];
                    if (label.length == 0) continue;
                    // Prefer a title that advertises a project over auxiliary FL windows.
                    if (title.length == 0) title = label;
                    if ([label rangeOfString:@".flp" options:NSCaseInsensitiveSearch].location != NSNotFound) {
                        title = label;
                        break;
                    }
                }
            }
            [result addObject:@{
                @"id": [NSString stringWithFormat:@"%d", pid],
                @"title": title.length ? title : (app.localizedName ?: @"FL Studio"),
                @"document": document ?: @"",
                @"pid": @(pid)
            }];
        }
        if (list != NULL) CFRelease(list);
        NSData *bytes = [NSJSONSerialization dataWithJSONObject:result options:0 error:NULL];
        NSString *json = [[[NSString alloc] initWithData:bytes encoding:NSUTF8StringEncoding] autorelease];
        return strdup(json.UTF8String ?: "[]");
    }
}
