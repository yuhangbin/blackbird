//go:build darwin && cgo

#import "../../internal/systemproxy/BBProtocol.h"
#import <SystemConfiguration/SystemConfiguration.h>
#import <membership.h>
#import <grp.h>
#import <stdatomic.h>
#import "_cgo_export.h"

static BOOL isConsoleAdmin(uid_t uid) {
    uid_t console = 0;
    CFStringRef name = SCDynamicStoreCopyConsoleUser(NULL, &console, NULL);
    if (!name) return NO;
    CFRelease(name);
    if (uid == 0 || console != uid) return NO;
    uuid_t user, group;
    int member = 0;
    struct group buf, *admins = NULL;
    char storage[16384];
    return getgrnam_r("admin", &buf, storage, sizeof(storage), &admins) == 0 &&
           admins && mbr_uid_to_uuid(uid,user) == 0 &&
           mbr_gid_to_uuid(admins->gr_gid,group) == 0 &&
           mbr_check_membership(user,group,&member) == 0 && member;
}

@interface BBSession : NSObject <BBProxyProtocol>
@property (nonatomic) unsigned long long number;
@end

@implementation BBSession
- (void)tunnelHandle:(void (^)(NSFileHandle *))reply {
    @autoreleasepool {
        NSXPCConnection *peer = [NSXPCConnection currentConnection];
        if (!peer || !isConsoleAdmin(peer.effectiveUserIdentifier)) { [peer invalidate]; return; }
        int fd = bb_tunnel_fd(self.number);
        reply(fd < 0 ? nil : [[[NSFileHandle alloc] initWithFileDescriptor:fd closeOnDealloc:YES] autorelease]);
    }
}
- (void)request:(NSData *)data reply:(void (^)(NSData *))reply {
    @autoreleasepool {
        NSXPCConnection *peer = [NSXPCConnection currentConnection];
        if (!peer || !isConsoleAdmin(peer.effectiveUserIdentifier) || data.length > 1024) {
            [peer invalidate];
            return;
        }
        char *out = bb_perform(self.number, (void *)data.bytes, (int)data.length);
        if (!out) {
            [peer invalidate];
            return;
        }
        reply([NSData dataWithBytes:out length:strlen(out)]);
        free(out);
    }
}
@end

@interface BBListener : NSObject <NSXPCListenerDelegate>
@end
@implementation BBListener
- (BOOL)listener:(NSXPCListener *)listener shouldAcceptNewConnection:(NSXPCConnection *)peer {
    if (!isConsoleAdmin(peer.effectiveUserIdentifier)) return NO;
    static atomic_ullong counter;
    unsigned long long number = atomic_fetch_add(&counter,1)+1;
    BBSession *session = [[[BBSession alloc] init] autorelease];
    session.number = number;
    peer.exportedInterface = [NSXPCInterface interfaceWithProtocol:@protocol(BBProxyProtocol)];
    peer.exportedObject = session;
    peer.invalidationHandler = ^{ bb_lost(number); };
    [peer activate];
    return YES;
}
@end

int bb_listen(void) {
    @autoreleasepool {
        if (@available(macOS 13.0, *)) {
            NSString *requirement = BBRequirement(BB_APP);
            if (!requirement) return 1;
            NSXPCListener *listener = [[NSXPCListener alloc] initWithMachServiceName:BB_DAEMON];
            [listener setConnectionCodeSigningRequirement:requirement];
            listener.delegate = [[BBListener alloc] init];
            [listener activate];
            dispatch_main();
        }
        return 1;
    }
}
