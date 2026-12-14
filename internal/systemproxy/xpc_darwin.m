//go:build darwin && cgo

#import "BBProtocol.h"
#include <fcntl.h>
#import <ServiceManagement/ServiceManagement.h>

#ifdef BB_LOCAL_BUILD
// Pin the *running* client, even if its on-disk executable was replaced
// between launch and the administrator approving the installation.
char *bb_client_hash(void) {
    @autoreleasepool {
        SecCodeRef code = NULL;
        CFDictionaryRef info = NULL;
        if (SecCodeCopySelf(kSecCSDefaultFlags, &code) != errSecSuccess) return NULL;
        OSStatus status = SecCodeCopySigningInformation(code, kSecCSSigningInformation, &info);
        CFRelease(code);
        if (status != errSecSuccess || !info) return NULL;
        NSData *hash = ((NSDictionary *)info)[(NSString *)kSecCodeInfoUnique];
        char hex[41];
        BOOL ok = hash.length == 20;
        if (ok) {
            const unsigned char *bytes = hash.bytes;
            for (int i = 0; i < 20; i++) snprintf(hex+2*i, 3, "%02x", bytes[i]);
        }
        CFRelease(info);
        return ok ? strdup(hex) : NULL;
    }
}

char *bb_helper_hash(void) {
    @autoreleasepool {
        NSString *hash = [NSBundle mainBundle].infoDictionary[BB_LOCAL_HASH_KEY];
        return BBLocalRequirement(BB_DAEMON, hash) ? strdup(hash.UTF8String) : NULL;
    }
}

int bb_helper_state(void) {
    @autoreleasepool {
        if (@available(macOS 13.0, *)) {
            if (![[NSBundle mainBundle].bundleIdentifier isEqual:BB_APP] || !BBRequirement(BB_DAEMON)) return 0;
            NSString *path = @"/Library/LaunchDaemons/" BB_PLIST;
            if (![[NSFileManager defaultManager] fileExistsAtPath:path]) return 1;
            NSURL *url = [NSURL fileURLWithPath:path];
            if ([SMAppService statusForLegacyURL:url] == SMAppServiceStatusRequiresApproval) return 3;
            // XPC ping verifies the actual service, including just after bootstrap.
            return 2;
        }
        return 0;
    }
}
#else
API_AVAILABLE(macos(13.0))
static SMAppService *daemonService(void) {
    NSBundle *app = [NSBundle mainBundle];
    if (![app.bundleIdentifier isEqual:BB_APP] || ![app.bundlePath.pathExtension isEqual:@"app"]) return nil;
    return [SMAppService daemonServiceWithPlistName:BB_PLIST];
}

int bb_helper_state(void) {
    @autoreleasepool {
        if (@available(macOS 13.0, *)) {
            SMAppService *service = daemonService();
            if (!service || !BBRequirement(BB_DAEMON)) return 0;
            switch (service.status) {
                case SMAppServiceStatusNotRegistered: return 1;
                case SMAppServiceStatusEnabled: return 2;
                case SMAppServiceStatusRequiresApproval: return 3;
                case SMAppServiceStatusNotFound: {
                    // A freshly copied bundle can report NotFound until the
                    // first register call. Distinguish it from missing files.
                    NSString *base = [NSBundle mainBundle].bundlePath;
                    NSFileManager *fs = [NSFileManager defaultManager];
                    return [fs fileExistsAtPath:[base stringByAppendingPathComponent:@"Contents/Library/LaunchDaemons/" BB_PLIST]]
                        && [fs isExecutableFileAtPath:[base stringByAppendingPathComponent:@"Contents/MacOS/BlackbirdProxyHelper"]] ? 1 : 4;
                }
                default: return 4;
            }
        }
        return 0;
    }
}

char *bb_register(int install) {
    @autoreleasepool {
        if (@available(macOS 13.0, *)) {
            SMAppService *service = daemonService();
            NSError *error = nil;
            BOOL ok = install ? [service registerAndReturnError:&error] : [service unregisterAndReturnError:&error];
            if (ok) return NULL;
            NSString *desc = [NSString stringWithFormat:@"%@ (%@ %ld)",error.localizedDescription,error.domain,(long)error.code];
            return strdup(desc.UTF8String);
        }
        return strdup("需要 macOS 13 或更新版本");
    }
}
#endif

void bb_settings(void) {
    @autoreleasepool {
        if (@available(macOS 13.0, *)) [SMAppService openSystemSettingsLoginItems];
    }
}

void *bb_connect(void) {
    @autoreleasepool {
        if (@available(macOS 13.0, *)) {
            NSString *requirement = BBRequirement(BB_DAEMON);
            if (!requirement) return NULL;
            NSXPCConnection *c = [[NSXPCConnection alloc] initWithMachServiceName:BB_DAEMON options:NSXPCConnectionPrivileged];
            c.remoteObjectInterface = [NSXPCInterface interfaceWithProtocol:@protocol(BBProxyProtocol)];
            [c setCodeSigningRequirement:requirement];
            [c activate];
            return c;
        }
        return NULL;
    }
}

void bb_disconnect(void *context) {
    @autoreleasepool {
        NSXPCConnection *connection = context;
        [connection invalidate];
        [connection release];
    }
}

// Keep response storage on the ObjC heap. A late completion must never write
// into a Go stack frame or a freed C buffer after the deadline.
@interface BBReply : NSObject {
    NSCondition *_lock;
    NSData *_value;
    BOOL _done;
}
- (void)finish:(NSData *)data;
- (char *)waitForResult;
@end

@implementation BBReply
- (instancetype)init {
    if ((self = [super init])) _lock = [[NSCondition alloc] init];
    return self;
}
- (void)dealloc {
    [_lock release];
    [_value release];
    [super dealloc];
}
- (void)finish:(NSData *)data {
    [_lock lock];
    if (!_done) {
        if (data.length <= 16384) _value = [data copy];
        _done = YES;
        [_lock signal];
    }
    [_lock unlock];
}
- (char *)waitForResult {
    NSDate *deadline = [NSDate dateWithTimeIntervalSinceNow:10];
    [_lock lock];
    while (!_done && [_lock waitUntilDate:deadline]) {}
    char *out = _value.length ? strndup(_value.bytes,_value.length) : NULL;
    [_lock unlock];
    return out;
}
@end

char *bb_exchange(void *context, const char *json) {
    @autoreleasepool {
        NSXPCConnection *connection = context;
        BBReply *result = [[BBReply alloc] init];
        id<BBProxyProtocol> proxy = [connection remoteObjectProxyWithErrorHandler:^(NSError *err) {
            [result finish:nil];
        }];
        [proxy request:[NSData dataWithBytes:json length:strlen(json)] reply:^(NSData *data) {
            [result finish:data];
        }];
        char *out = [result waitForResult];
        [result release];
        return out;
    }
}

// Only the reply block owns the handle until we duplicate it. A late reply
// after timeout cannot install a descriptor in the caller.
int bb_tun_fd(void *context) {
    @autoreleasepool {
        NSXPCConnection *connection = context;
        NSCondition *lock = [[[NSCondition alloc] init] autorelease];
        __block BOOL done = NO;
        __block int fd = -1;
        void (^finish)(NSFileHandle *) = ^(NSFileHandle *handle) {
            [lock lock];
            if (!done) {
                if (handle) fd = fcntl(handle.fileDescriptor, F_DUPFD_CLOEXEC, 0);
                done = YES;
                [lock signal];
            }
            [lock unlock];
        };
        id<BBProxyProtocol> proxy = [connection remoteObjectProxyWithErrorHandler:^(NSError *error) {finish(nil);}];
        [proxy tunnelHandle:finish];
        [lock lock];
        NSDate *deadline = [NSDate dateWithTimeIntervalSinceNow:5];
        while (!done && [lock waitUntilDate:deadline]) {}
        done = YES;
        [lock unlock];
        return fd;
    }
}
