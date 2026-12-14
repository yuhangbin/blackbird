// Exercise Foundation's actual peer checks without registering a Mach service.
#import "BBProtocol.h"

char *bb_client_hash(void);
char *bb_helper_hash(void);

@interface Echo : NSObject<NSXPCListenerDelegate, BBProxyProtocol>
@end
@implementation Echo
- (BOOL)listener:(NSXPCListener *)listener shouldAcceptNewConnection:(NSXPCConnection *)peer {
    peer.exportedInterface = [NSXPCInterface interfaceWithProtocol:@protocol(BBProxyProtocol)];
    peer.exportedObject = self;
    [peer resume];
    return YES;
}
- (void)tunnelHandle:(void (^)(NSFileHandle *))reply { reply(nil); }
- (void)request:(NSData *)data reply:(void (^)(NSData *))reply { reply(data); }
@end

static int exchange(NSString *client, NSString *service) {
    NSXPCListener *listener = [NSXPCListener anonymousListener];
    Echo *server = [Echo new];
    listener.delegate = server;
    [listener setConnectionCodeSigningRequirement:client];
    [listener resume];
    NSXPCConnection *c = [[NSXPCConnection alloc] initWithListenerEndpoint:listener.endpoint];
    c.remoteObjectInterface = [NSXPCInterface interfaceWithProtocol:@protocol(BBProxyProtocol)];
    [c setCodeSigningRequirement:service];
    [c resume];
    dispatch_semaphore_t done = dispatch_semaphore_create(0);
    __block int result = -1;
    id<BBProxyProtocol> proxy = [c remoteObjectProxyWithErrorHandler:^(NSError *error) {
        result = 0;
        dispatch_semaphore_signal(done);
    }];
    NSData *ping = [@"ping" dataUsingEncoding:NSUTF8StringEncoding];
    [proxy request:ping reply:^(NSData *out) {
        result = [out isEqual:ping] ? 1 : -1;
        dispatch_semaphore_signal(done);
    }];
    long timeout = dispatch_semaphore_wait(done, dispatch_time(DISPATCH_TIME_NOW, 3*NSEC_PER_SEC));
    [c invalidate];
    [listener invalidate];
    [server release];
    [c release];
    return timeout ? -1 : result;
}

int main(int argc, const char **argv) {
    @autoreleasepool {
        if (argc != 3) return 1;
        char *client = bb_client_hash(), *helper = bb_helper_hash();
        if (!client || !helper || strcmp(client, argv[1]) || strcmp(helper, argv[2])) return 2;
        unsetenv(BB_LOCAL_CLIENT_ENV);
        if (BBRequirement(BB_APP)) return 3;
        setenv(BB_LOCAL_CLIENT_ENV, "zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz", 1);
        if (BBRequirement(BB_APP)) return 4;
        setenv(BB_LOCAL_CLIENT_ENV, client, 1);
        NSString *match = BBRequirement(BB_APP);
        // Both peers of this anonymous connection run in the test app.
        NSString *wrong = BBLocalRequirement(BB_APP, [NSString stringWithUTF8String:helper]);
        if (!match || !BBRequirement(BB_DAEMON) || !wrong) return 5;
        if (exchange(match, match) != 1) return 6;
        if (exchange(wrong, match) != 0 || exchange(match, wrong) != 0) return 7;
        return 0;
    }
}
