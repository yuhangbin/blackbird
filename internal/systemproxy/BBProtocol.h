#pragma once
#import <Foundation/Foundation.h>
#import <Security/Security.h>

#define BB_APP @"io.blackbirdproxy.Blackbird"
#define BB_DAEMON @"io.blackbirdproxy.Blackbird.ProxyHelper"
#define BB_PLIST BB_DAEMON @".plist"

@protocol BBProxyProtocol
- (void)request:(NSData *)request reply:(void (^)(NSData *))reply;
- (void)tunnelHandle:(void (^)(NSFileHandle *))reply;
@end

#ifdef BB_LOCAL_BUILD
// The signed app seals the helper hash. Only launchd supplies the client
// hash to the root helper, from the administrator-installed job definition.
#define BB_LOCAL_HASH_KEY @"BlackbirdLocalHelperCDHash"
#define BB_LOCAL_CLIENT_ENV "BLACKBIRD_CLIENT_CDHASH"
static NSString *BBLocalRequirement(NSString *identifier, NSString *hash) {
    if (![hash isKindOfClass:NSString.class] || hash.length != 40 ||
        [hash rangeOfCharacterFromSet:[[NSCharacterSet characterSetWithCharactersInString:@"0123456789abcdef"] invertedSet]].location != NSNotFound) return nil;
    return [NSString stringWithFormat:
        @"identifier \"%@\" and cdhash H\"%@\" and !(entitlement[\"com.apple.security.get-task-allow\"] exists)",
        identifier, hash];
}

static NSString *BBRequirement(NSString *identifier) {
    if ([identifier isEqual:BB_APP]) {
        const char *hash = getenv(BB_LOCAL_CLIENT_ENV);
        return hash ? BBLocalRequirement(identifier, [NSString stringWithUTF8String:hash]) : nil;
    }
    if (![identifier isEqual:BB_DAEMON]) return nil;
    return BBLocalRequirement(identifier, [NSBundle mainBundle].infoDictionary[BB_LOCAL_HASH_KEY]);
}
#else
// Apple builds only accept the other end from their own Apple team.
static NSString *BBRequirement(NSString *identifier) {
    SecCodeRef code = NULL;
    CFDictionaryRef info = NULL;
    if (SecCodeCopySelf(kSecCSDefaultFlags,&code) != errSecSuccess) return nil;
    OSStatus status = SecCodeCopySigningInformation(code,kSecCSSigningInformation,&info);
    CFRelease(code);
    if (status != errSecSuccess || !info) return nil;
    NSString *team = [(NSDictionary *)info objectForKey:(NSString *)kSecCodeInfoTeamIdentifier];
    NSString *requirement = nil;
    if (team.length == 10 &&
        [team rangeOfCharacterFromSet:[[NSCharacterSet characterSetWithCharactersInString:@"ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"] invertedSet]].location == NSNotFound) {
        requirement = [NSString stringWithFormat:
            @"anchor apple generic and identifier \"%@\" and certificate leaf[subject.OU] = \"%@\" and !(entitlement[\"com.apple.security.get-task-allow\"] exists)",
            identifier, team];
    }
    CFRelease(info);
    return requirement;
}
#endif
