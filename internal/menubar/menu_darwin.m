//go:build darwin && cgo

#import <AppKit/AppKit.h>
#import "_cgo_export.h"

// AppKit objects, including the latest immutable presentation snapshot, are
// accessed exclusively on the application thread.
static NSDictionary *latest;
static NSStatusItem *statusItem;
static NSTextField *heading, *subtitle, *totals, *summary, *light;
static BOOL busy;
static BOOL probePending;
static NSString *probeIssue;

static NSImage *symbol(NSString *name, CGFloat size) {
    NSImage *image = [NSImage imageWithSystemSymbolName:name accessibilityDescription:nil];
    return [image imageWithSymbolConfiguration:
        [NSImageSymbolConfiguration configurationWithPointSize:size weight:NSFontWeightMedium]];
}

static void drawStatusIcon(NSString *state, BOOL working) {
    NSImage *indicator = nil;
    if (working) indicator = symbol(@"hourglass", 16);
    else if ([state isEqual:@"error"]) indicator = symbol(@"exclamationmark.triangle.fill", 16);
    if (indicator) {
        NSSize sz = indicator.size;
        CGFloat scale = MIN(20.0 / MAX(1,sz.width), 18.0 / MAX(1,sz.height));
        CGFloat w = round(sz.width * scale), h = round(sz.height * scale);
        [indicator drawInRect:NSMakeRect(round((21-w)/2), round((22-h)/2), w, h)];
        return;
    }

    // Bass clef in the unflipped 21 × 22 pt status icon area.
    CGFloat alpha = [state isEqual:@"pending"] ? 0.6 : 1;
    [[NSColor.blackColor colorWithAlphaComponent:alpha] set];
    NSBezierPath *arc = [NSBezierPath bezierPath];
    arc.lineWidth = 1.75;
    arc.lineCapStyle = NSLineCapStyleRound;
    // Start with a golden-angle curl, then follow the Fibonacci spiral.
    // Offset centers by the difference in radii to keep each join tangent.
    const CGFloat goldenAngle = 180 * (3 - sqrt(5.0));
    const CGFloat unit = 1.2;
    NSPoint center = NSMakePoint(6.5, 12.75);
    [arc appendBezierPathWithArcWithCenter:NSMakePoint(center.x - unit, center.y + unit)
        radius:unit startAngle:goldenAngle - 90 endAngle:-90 clockwise:YES];
    [arc appendBezierPathWithArcWithCenter:NSMakePoint(center.x - unit, center.y + 2 * unit)
        radius:2 * unit startAngle:270 endAngle:180 clockwise:YES];
    [arc appendBezierPathWithArcWithCenter:NSMakePoint(center.x, center.y + 2 * unit)
        radius:3 * unit startAngle:180 endAngle:90 clockwise:YES];
    [arc appendBezierPathWithArcWithCenter:center
        radius:5 * unit startAngle:90 endAngle:0 clockwise:YES];
    [arc appendBezierPathWithArcWithCenter:NSMakePoint(center.x - 3 * unit, center.y)
        radius:8 * unit startAngle:0 endAngle:-85 clockwise:YES];
    [arc stroke];
    [[NSBezierPath bezierPathWithOvalInRect:NSMakeRect(16.25, 15.25, 2.5, 2.5)] fill];
    [[NSBezierPath bezierPathWithOvalInRect:NSMakeRect(16.25, 10.25, 2.5, 2.5)] fill];
}

// A single template image keeps both the clef and the monospaced, right-aligned
// rates legible over changing wallpapers and while the item is highlighted.
static NSImage *barImage(NSDictionary *data) {
    NSString *state = data[@"State"];
    BOOL working = busy || [data[@"Testing"] boolValue];
    BOOL idle = [state isEqual:@"idle"];
    NSImage *image = [NSImage imageWithSize:NSMakeSize(idle ? 21 : 81, 22) flipped:NO
        drawingHandler:^BOOL(NSRect bounds) {
            drawStatusIcon(state, working);
            if (idle) return YES;
            NSDictionary *attrs = @{NSFontAttributeName:
                [NSFont monospacedDigitSystemFontOfSize:9 weight:NSFontWeightSemibold],
                NSForegroundColorAttributeName:NSColor.blackColor};
            NSArray *rates = @[data[@"Upload"] ?: @"—", data[@"Download"] ?: @"—"];
            for (NSUInteger i = 0; i < 2; i++) {
                NSString *rate = rates[i];
                CGFloat y = i == 0 ? 11 : 0;
                [(i == 0 ? @"↑" : @"↓") drawAtPoint:NSMakePoint(24, y) withAttributes:attrs];
                CGFloat width = [rate sizeWithAttributes:attrs].width;
                [rate drawAtPoint:NSMakePoint(floor(80-width), y) withAttributes:attrs];
            }
            return YES;
        }];
    image.template = YES;
    return image;
}

static NSTextField *label(NSView *parent, NSRect frame, NSFont *font, NSColor *color) {
    NSTextField *field = [NSTextField labelWithString:@""];
    field.frame = frame;
    field.font = font;
    field.textColor = color;
    field.lineBreakMode = NSLineBreakByTruncatingTail;
    [parent addSubview:field];
    return field;
}

static NSString *shortTitle(NSString *title) {
    if (title.length <= 70) return title;
    NSRange range = [title rangeOfComposedCharacterSequencesForRange:NSMakeRange(0, 68)];
    return [[title substringWithRange:range] stringByAppendingString:@"…"];
}

// A fixed tab stop keeps the names aligned as milliseconds arrive. Keep
// the same textual title for VoiceOver and native menu search.
static void latencyTitle(NSMenuItem *row, NSString *name, NSString *delay) {
    NSString *title = [NSString stringWithFormat:@"%@\t%@", delay, name];
    if ([row.title isEqual:title]) return;
    NSColor *color = NSColor.secondaryLabelColor;
    if ([delay hasSuffix:@" ms"]) {
        NSInteger ms = delay.integerValue;
        color = ms < 500 ? NSColor.systemGreenColor :
            ms < 1000 ? NSColor.systemOrangeColor : NSColor.systemRedColor;
    }
    else if ([delay isEqual:@"失败"]) color = NSColor.systemRedColor;
    else if ([delay isEqual:@"测速中"]) color = NSColor.systemOrangeColor;
    NSMutableParagraphStyle *style = [[[NSMutableParagraphStyle alloc] init] autorelease];
    style.tabStops = @[[[[NSTextTab alloc] initWithTextAlignment:NSTextAlignmentLeft
                                                       location:72 options:@{}] autorelease]];
    NSMutableAttributedString *text = [[[NSMutableAttributedString alloc]
        initWithString:title attributes:@{NSParagraphStyleAttributeName:style,
            NSFontAttributeName:[NSFont menuFontOfSize:0]}] autorelease];
    [text addAttributes:@{NSForegroundColorAttributeName:color,
        NSFontAttributeName:[NSFont monospacedDigitSystemFontOfSize:12 weight:NSFontWeightMedium]}
        range:NSMakeRange(0, delay.length)];
    row.title = title;
    row.attributedTitle = text;
}

// A normal NSMenuItem ends tracking before its action is delivered. This
// embedded control owns the click, so neither menu needs to be reopened.
@interface BBLatencyButton : NSButton
@property(nonatomic) CGFloat fraction;
- (void)update:(NSDictionary *)entry;
@end

@implementation BBLatencyButton
- (instancetype)initWithFrame:(NSRect)frame {
    if ((self = [super initWithFrame:frame])) {
        self.bordered = NO;
        self.autoresizingMask = NSViewWidthSizable;
        self.target = self;
        self.action = @selector(toggleBatch:);
    }
    return self;
}

- (BOOL)acceptsFirstMouse:(NSEvent *)event { return YES; }

- (void)toggleBatch:(id)sender {
    NSString *key = self.enclosingMenuItem.representedObject;
    if (busy || probePending || !key.length) return;
    [probeIssue release];
    probeIssue = nil;
    probePending = YES;
    self.enabled = NO;
    bbMenuAction((char *)key.UTF8String);
}

- (void)update:(NSDictionary *)entry {
    self.enclosingMenuItem.representedObject = entry[@"Action"];
    self.title = entry[@"Button"];
    self.fraction = [entry[@"Progress"] doubleValue];
    self.toolTip = probeIssue ?: entry[@"Detail"];
    self.enabled = !busy && !probePending;
    [self setAccessibilityLabel:self.title];
    [self setAccessibilityValue:probeIssue ?: entry[@"Title"]];
    self.needsDisplay = YES;
}

- (void)drawRect:(NSRect)dirtyRect {
    CGFloat width = NSWidth(self.bounds);
    NSColor *accent = NSColor.controlAccentColor;
    NSColor *actionColor = self.enabled ? accent : NSColor.disabledControlTextColor;
    NSDictionary *style = @{NSFontAttributeName:[NSFont systemFontOfSize:12 weight:NSFontWeightMedium],
                             NSForegroundColorAttributeName:actionColor};
    NSSize size = [self.title sizeWithAttributes:style];
    NSRect pill = NSMakeRect(width - size.width - 32, 7, size.width + 18, 22);
    [[actionColor colorWithAlphaComponent:self.highlighted ? 0.24 : 0.11] setFill];
    [[NSBezierPath bezierPathWithRoundedRect:pill xRadius:11 yRadius:11] fill];
    [self.title drawAtPoint:NSMakePoint(NSMinX(pill) + 9, round(NSMidY(pill)-size.height/2))
             withAttributes:style];

    NSString *caption = probeIssue ?: self.enclosingMenuItem.title;
    // Changing the button from Stop to Retest must not resize the progress bar.
    CGFloat span = width - 116;
    BOOL showBar = !probeIssue && (self.fraction > 0 ||
        [self.enclosingMenuItem.representedObject isEqual:@"probe-stop"]);
    NSMutableParagraphStyle *para = [[[NSMutableParagraphStyle alloc] init] autorelease];
    para.lineBreakMode = NSLineBreakByTruncatingTail;
    [caption drawInRect:NSMakeRect(18, showBar ? 3 : 9, span, 18)
        withAttributes:@{NSFontAttributeName:[NSFont monospacedDigitSystemFontOfSize:13 weight:NSFontWeightMedium],
                         NSForegroundColorAttributeName:probeIssue ? NSColor.systemRedColor : NSColor.labelColor,
                         NSParagraphStyleAttributeName:para}];
    if (showBar) {
        NSRect track = NSMakeRect(18, 24, span, 3);
        [NSColor.quaternaryLabelColor setFill];
        [[NSBezierPath bezierPathWithRoundedRect:track xRadius:1.5 yRadius:1.5] fill];
        track.size.width *= self.fraction;
        [accent setFill];
        [[NSBezierPath bezierPathWithRoundedRect:track xRadius:1.5 yRadius:1.5] fill];
    }
}
@end

// Update in place while tracking. Never move a node under the pointer or
// turn a stale row into an action for a different node.
static void refreshProbes(NSMenu *menu, NSArray *items, NSUInteger offset) {
    for (NSUInteger i = 0; i < items.count && i + offset < (NSUInteger)menu.numberOfItems; i++) {
        NSDictionary *entry = items[i];
        NSMenuItem *row = [menu itemAtIndex:i + offset];
        NSString *key = row.representedObject;
        if (entry[@"Delay"] && [key isEqual:entry[@"Action"]]) {
            latencyTitle(row, shortTitle(entry[@"Title"]), entry[@"Delay"]);
        } else if ([row.view isKindOfClass:BBLatencyButton.class] && entry[@"Button"]) {
            if (![row.title isEqual:entry[@"Title"]]) row.title = entry[@"Title"];
            [(BBLatencyButton *)row.view update:entry];
        } else if (row.submenu && entry[@"Children"]) {
            refreshProbes(row.submenu,entry[@"Children"],0);
        }
    }
}

static void render(void) {
    if (!latest || !statusItem) return;
    NSStatusBarButton *button = statusItem.button;
    button.image = barImage(latest);
    button.toolTip = latest[@"Tip"];
    [button setAccessibilityLabel:latest[@"Tip"]];
    heading.stringValue = busy ? @"正在处理…" : latest[@"Title"];
    subtitle.stringValue = latest[@"Subtitle"];
    totals.stringValue = latest[@"Totals"];
    summary.stringValue = latest[@"Summary"];
    if (heading) refreshProbes(statusItem.menu,latest[@"Items"],2);
    NSString *state = latest[@"State"];
    light.textColor = busy ? NSColor.systemOrangeColor :
        [state isEqual:@"ok"] ? NSColor.systemGreenColor :
        [state isEqual:@"pending"] ? NSColor.systemOrangeColor :
        [state isEqual:@"error"] ? NSColor.systemRedColor : NSColor.tertiaryLabelColor;
}

@interface BBMenuDelegate : NSObject <NSApplicationDelegate, NSMenuDelegate>
@end

@implementation BBMenuDelegate
- (void)applicationDidFinishLaunching:(NSNotification *)notification {
    NSBundle *app = NSBundle.mainBundle;
    if (app.infoDictionary[@"BlackbirdDistribution"] &&
        ![app.bundlePath isEqual:@"/Applications/Blackbird.app"]) {
        NSAlert *alert = [[[NSAlert alloc] init] autorelease];
        alert.messageText = @"请先将 Blackbird 拖入「应用程序」";
        alert.informativeText = @"完成复制后，推出磁盘映像，从「应用程序」打开 Blackbird。";
        [alert runModal];
        [NSApp terminate:nil];
        return;
    }
    statusItem = [[[NSStatusBar systemStatusBar] statusItemWithLength:NSVariableStatusItemLength] retain];
    statusItem.button.image = barImage(@{@"State":@"idle"});
    statusItem.button.toolTip = @"Blackbird";
    NSMenu *menu = [[[NSMenu alloc] initWithTitle:@"Blackbird"] autorelease];
    menu.delegate = self;
    menu.autoenablesItems = NO;
    statusItem.menu = menu;
    render();
    bbMenuReady();
}

- (void)appendItems:(NSArray *)items toMenu:(NSMenu *)menu {
    for (NSDictionary *entry in items) {
        NSString *title = entry[@"Title"];
        if (title.length == 0) {
            [menu addItem:NSMenuItem.separatorItem];
            continue;
        }
        title = shortTitle(title);
        NSString *key = entry[@"Action"];
        if (entry[@"Button"]) {
            NSMenuItem *row = [menu addItemWithTitle:title action:NULL keyEquivalent:@""];
            BBLatencyButton *button = [[[BBLatencyButton alloc] initWithFrame:NSMakeRect(0,0,250,36)] autorelease];
            row.view = button;
            row.enabled = YES;
            [button update:entry];
            continue;
        }
        NSMenuItem *row = [menu addItemWithTitle:title action:@selector(selectItem:) keyEquivalent:@""];
        row.target = self;
        row.representedObject = key;
        if (entry[@"Delay"]) latencyTitle(row, title, entry[@"Delay"]);
        row.toolTip = entry[@"Detail"];
        row.state = [entry[@"Checked"] boolValue] ? NSControlStateValueOn : NSControlStateValueOff;
        if (entry[@"Icon"]) row.image = symbol(entry[@"Icon"], 13);
        if ([entry[@"Children"] count]) {
            NSMenu *sub = [[[NSMenu alloc] initWithTitle:title] autorelease];
            sub.autoenablesItems = NO;
            [self appendItems:entry[@"Children"] toMenu:sub];
            row.submenu = sub;
            row.enabled = YES;
        } else {
            row.enabled = key.length && (!busy || [key hasPrefix:@"copy:"]);
        }
    }
}

- (void)menuNeedsUpdate:(NSMenu *)menu {
    // Keep targets stable while the pointer moves over the open menu.
    // Header fields and the status item continue updating during tracking.
    heading = subtitle = totals = summary = light = nil;
    [menu removeAllItems];
    NSView *header = [[[NSView alloc] initWithFrame:NSMakeRect(0,0,306,98)] autorelease];
    NSFont *small = [NSFont monospacedDigitSystemFontOfSize:12 weight:NSFontWeightRegular];
    light = label(header,NSMakeRect(16,72,15,17),[NSFont systemFontOfSize:11],NSColor.systemGrayColor);
    light.stringValue = @"●";
    heading = label(header,NSMakeRect(32,71,260,20),
        [NSFont monospacedDigitSystemFontOfSize:14 weight:NSFontWeightSemibold],NSColor.labelColor);
    subtitle = label(header,NSMakeRect(16,49,274,19),[NSFont systemFontOfSize:13],NSColor.labelColor);
    totals = label(header,NSMakeRect(16,27,274,18),small,NSColor.secondaryLabelColor);
    summary = label(header,NSMakeRect(16,7,274,18),small,NSColor.secondaryLabelColor);
    NSMenuItem *top = [[[NSMenuItem alloc] init] autorelease];
    top.view = header;
    [menu addItem:top];
    [menu addItem:NSMenuItem.separatorItem];
    [self appendItems:latest[@"Items"] toMenu:menu];
    render();
}

- (void)menuDidClose:(NSMenu *)menu {
    heading = subtitle = totals = summary = light = nil;
    [probeIssue release];
    probeIssue = nil;
}

- (void)selectItem:(NSMenuItem *)sender {
    NSString *key = sender.representedObject;
    if ([key isEqual:@"about"]) {
        if (@available(macOS 14.0, *)) [NSApp activate];
        else [NSApp activateIgnoringOtherApps:YES];
        [NSApp orderFrontStandardAboutPanel:nil];
        return;
    }
    if ([key isEqual:@"hide"]) { [NSApp terminate:nil]; return; }
    if ([key hasPrefix:@"copy:"]) {
        NSPasteboard *paste = NSPasteboard.generalPasteboard;
        [paste clearContents];
        [paste setString:[key substringFromIndex:5] forType:NSPasteboardTypeString];
        return;
    }
    if (busy || probePending || !key.length) return;
    busy = YES;
    render();
    bbMenuAction((char *)key.UTF8String);
}
@end

void bbMenuRun(void) {
    @autoreleasepool {
        [NSApplication sharedApplication];
        [NSApp setActivationPolicy:NSApplicationActivationPolicyAccessory];
        BBMenuDelegate *delegate = [[BBMenuDelegate alloc] init];
        NSApp.delegate = delegate;
        [NSApp run];
        [delegate release];
    }
}

void bbMenuUpdate(const char *raw) {
    @autoreleasepool {
        NSData *data = [NSData dataWithBytes:raw length:strlen(raw)];
        CFRunLoopPerformBlock(CFRunLoopGetMain(),kCFRunLoopCommonModes,^{
            @autoreleasepool {
                NSDictionary *next = [NSJSONSerialization JSONObjectWithData:data options:0 error:NULL];
                if (!next) return;
                [latest release];
                latest = [next retain];
                render();
            }
        });
        CFRunLoopWakeUp(CFRunLoopGetMain());
    }
}

static BOOL alert(NSString *title, NSString *text, BOOL confirm) {
    if (@available(macOS 14.0, *)) [NSApp activate];
    else [NSApp activateIgnoringOtherApps:YES];
    NSAlert *box = [[[NSAlert alloc] init] autorelease];
    box.messageText = title;
    box.informativeText = text;
    box.alertStyle = NSAlertStyleWarning;
    [box addButtonWithTitle:confirm ? @"取消" : @"知道了"];
    if (confirm) [box addButtonWithTitle:@"继续"];
    return [box runModal] == NSAlertSecondButtonReturn;
}

int bbMenuConfirm(const char *title, const char *text) {
    __block BOOL yes = NO;
    dispatch_sync(dispatch_get_main_queue(), ^{
        @autoreleasepool {
            yes = alert([NSString stringWithUTF8String:title], [NSString stringWithUTF8String:text], YES);
        }
    });
    return yes;
}

void bbMenuFinish(const char *errorText, int quit) {
    @autoreleasepool {
        NSString *text = [NSString stringWithUTF8String:errorText];
        CFRunLoopPerformBlock(CFRunLoopGetMain(), kCFRunLoopCommonModes, ^{
            if (probePending) {
                probePending = NO;
                [probeIssue release];
                probeIssue = text.length ? [text copy] : nil;
                render();
                return;
            }
            if (quit) { [NSApp terminate:nil]; return; }
            busy = NO;
            render();
            if (text.length) alert(@"Blackbird",text,NO);
        });
        CFRunLoopWakeUp(CFRunLoopGetMain());
    }
}
