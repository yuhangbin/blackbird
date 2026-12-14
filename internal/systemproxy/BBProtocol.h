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

// Pin the other end to our own Apple team and a separate designated identifier.
// A bare identifier, a path or a PID is not a proof of identity.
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
