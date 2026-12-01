//go:build darwin && cgo

#import <AppKit/AppKit.h>
#import <UniformTypeIdentifiers/UniformTypeIdentifiers.h>
#import <WebKit/WebKit.h>
#include <string.h>

extern int ftDesktopCanClose(void);

static NSWindow *desktopWindow;

static void stopDesktop(void) {
    [NSApp stop:nil];
    [NSApp postEvent:[NSEvent otherEventWithType:NSEventTypeApplicationDefined
        location:NSZeroPoint modifierFlags:0 timestamp:0 windowNumber:0
        context:nil subtype:0 data1:0 data2:0] atStart:NO];
}

void ftStopDesktop(void) { dispatch_async(dispatch_get_main_queue(), ^{ stopDesktop(); }); }

void ftShowDesktopError(const char *message) {
    @autoreleasepool {
        [NSApplication sharedApplication];
        NSAlert *alert = [[[NSAlert alloc] init] autorelease];
        alert.messageText = @"FruityTrack";
        alert.informativeText = [NSString stringWithUTF8String:message];
        [alert runModal];
    }
}

@interface FTDesktopDelegate : NSObject <NSApplicationDelegate, NSWindowDelegate, WKNavigationDelegate>
@property(retain) NSURL *startURL;
@property(retain) NSStatusItem *statusItem;
- (void)installStatusMenu;
- (void)removeStatusMenu;
@end

@implementation FTDesktopDelegate
- (void)dealloc {
    [self removeStatusMenu];
    [_startURL release];
    [super dealloc];
}

- (BOOL)windowShouldClose:(NSWindow *)window {
    if (self.statusItem != nil) {
        [window orderOut:nil];
        [NSApp setActivationPolicy:NSApplicationActivationPolicyAccessory];
        return NO;
    }
    if (ftDesktopCanClose()) return YES;
    NSBeep();
    return NO;
}

- (void)windowWillClose:(NSNotification *)notice { stopDesktop(); }

- (void)showMainWindow:(id)sender {
    if (desktopWindow == nil) return;
    [NSApp setActivationPolicy:NSApplicationActivationPolicyRegular];
    [desktopWindow deminiaturize:nil];
    [desktopWindow makeKeyAndOrderFront:nil];
    [NSApp activateIgnoringOtherApps:YES];
}

- (BOOL)applicationShouldHandleReopen:(NSApplication *)app hasVisibleWindows:(BOOL)visible {
    if (!visible) [self showMainWindow:nil];
    return YES;
}

- (void)quitFromStatusMenu:(id)sender { [NSApp terminate:sender]; }

- (void)installStatusMenu {
    self.statusItem = [[NSStatusBar systemStatusBar] statusItemWithLength:NSVariableStatusItemLength];
    if (self.statusItem == nil) return;
    NSStatusBarButton *button = self.statusItem.button;
    button.toolTip = @"FruityTrack";
    button.image = [NSImage imageWithSystemSymbolName:@"waveform" accessibilityDescription:@"FruityTrack"];
    if (button.image == nil) button.title = @"FT";

    NSMenu *menu = [[[NSMenu alloc] init] autorelease];
    NSMenuItem *show = [menu addItemWithTitle:@"Открыть FruityTrack" action:@selector(showMainWindow:) keyEquivalent:@""];
    show.target = self;
    [menu addItem:[NSMenuItem separatorItem]];
    NSMenuItem *quit = [menu addItemWithTitle:@"Выйти из FruityTrack" action:@selector(quitFromStatusMenu:) keyEquivalent:@""];
    quit.target = self;
    self.statusItem.menu = menu;
}

- (void)removeStatusMenu {
    if (self.statusItem == nil) return;
    [[NSStatusBar systemStatusBar] removeStatusItem:self.statusItem];
    self.statusItem = nil;
}

- (NSApplicationTerminateReply)applicationShouldTerminate:(NSApplication *)app {
    if (ftDesktopCanClose()) stopDesktop();
    else NSBeep();
    return NSTerminateCancel;
}

- (void)webView:(WKWebView *)webView decidePolicyForNavigationAction:(WKNavigationAction *)action
    decisionHandler:(void (^)(WKNavigationActionPolicy))decision {
    BOOL allowed = action.targetFrame.isMainFrame && [action.request.URL isEqual:self.startURL];
    decision(allowed ? WKNavigationActionPolicyAllow : WKNavigationActionPolicyCancel);
}
@end

static NSMenu *desktopMenu(void) {
    NSMenu *menu = [[[NSMenu alloc] init] autorelease];
    NSMenuItem *app = [[[NSMenuItem alloc] init] autorelease];
    [menu addItem:app];
    app.submenu = [[[NSMenu alloc] initWithTitle:@"FruityTrack"] autorelease];
    [app.submenu addItemWithTitle:@"Завершить FruityTrack" action:@selector(terminate:) keyEquivalent:@"q"];

    NSMenuItem *edit = [[[NSMenuItem alloc] init] autorelease];
    [menu addItem:edit];
    edit.submenu = [[[NSMenu alloc] initWithTitle:@"Правка"] autorelease];
    [edit.submenu addItemWithTitle:@"Вырезать" action:@selector(cut:) keyEquivalent:@"x"];
    [edit.submenu addItemWithTitle:@"Копировать" action:@selector(copy:) keyEquivalent:@"c"];
    [edit.submenu addItemWithTitle:@"Вставить" action:@selector(paste:) keyEquivalent:@"v"];
    [edit.submenu addItemWithTitle:@"Выделить всё" action:@selector(selectAll:) keyEquivalent:@"a"];
    return menu;
}

int ftRunDesktop(const char *address) {
    @autoreleasepool {
        if (![NSThread isMainThread]) return 0;
        NSURL *url = [NSURL URLWithString:[NSString stringWithUTF8String:address]];
        if (url == nil) return 0;

        NSApplication *app = [NSApplication sharedApplication];
        [app setActivationPolicy:NSApplicationActivationPolicyRegular];
        app.appearance = [NSAppearance appearanceNamed:NSAppearanceNameDarkAqua];
        app.mainMenu = desktopMenu();
        FTDesktopDelegate *delegate = [[[FTDesktopDelegate alloc] init] autorelease];
        delegate.startURL = url;
        app.delegate = delegate;
        [delegate installStatusMenu];

        NSRect screen = NSScreen.mainScreen.visibleFrame;
        CGFloat width = MIN(960, screen.size.width - 40);
        CGFloat height = MIN(620, screen.size.height - 44);
        NSWindowStyleMask style = NSWindowStyleMaskTitled | NSWindowStyleMaskClosable |
            NSWindowStyleMaskMiniaturizable | NSWindowStyleMaskResizable;
        NSWindow *window = [[[NSWindow alloc] initWithContentRect:NSMakeRect(0, 0, width, height)
            styleMask:style backing:NSBackingStoreBuffered defer:NO] autorelease];
        window.releasedWhenClosed = NO;
        window.title = @"FruityTrack";
        window.contentMinSize = NSMakeSize(740, 540);
        window.delegate = delegate;

        WKWebViewConfiguration *config = [[[WKWebViewConfiguration alloc] init] autorelease];
        config.websiteDataStore = [WKWebsiteDataStore nonPersistentDataStore];
        WKWebView *view = [[[WKWebView alloc] initWithFrame:window.contentView.bounds configuration:config] autorelease];
        view.navigationDelegate = delegate;
        view.underPageBackgroundColor = [NSColor colorWithRed:0.051 green:0.055 blue:0.067 alpha:1];
        window.contentView = view;
        desktopWindow = window;
        [view loadRequest:[NSURLRequest requestWithURL:url]];
        [window center];
        [window makeKeyAndOrderFront:nil];
        [app activateIgnoringOtherApps:YES];
        [app run];

        [delegate removeStatusMenu];
        desktopWindow = nil;
        window.delegate = nil;
        app.delegate = nil;
        [window close];
        return 1;
    }
}

char *ftDesktopBrowse(const char *initial, int folder) {
    __block char *selected = NULL;
    dispatch_sync(dispatch_get_main_queue(), ^{
        if (desktopWindow == nil) return;
        NSOpenPanel *panel = [NSOpenPanel openPanel];
        panel.title = folder ? @"Куда сохранить ZIP-архив FruityTrack?" : @"Выберите проект FL Studio";
        panel.canChooseDirectories = folder;
        panel.canCreateDirectories = folder;
        panel.canChooseFiles = !folder;
        panel.allowsMultipleSelection = NO;
        if (!folder) panel.allowedContentTypes = @[[UTType typeWithFilenameExtension:@"flp"]];
        if (*initial != '\0') {
            panel.directoryURL = [NSURL fileURLWithPath:[NSString stringWithUTF8String:initial] isDirectory:YES];
        }
        if ([panel runModal] == NSModalResponseOK) {
            const char *path = panel.URL.fileSystemRepresentation;
            if (path != NULL) selected = strdup(path);
        }
    });
    return selected;
}
