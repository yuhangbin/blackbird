//go:build darwin && cgo

#import <Foundation/Foundation.h>
#import <SystemConfiguration/SystemConfiguration.h>
#import <Security/Authorization.h>
#include <unistd.h>

// These functions exchange only JSON-compatible property lists. Refuse a
// non-JSON service rather than losing unknown keys during a round trip.
static NSString *primaryService(void) {
    for (NSString *key in @[@"State:/Network/Global/IPv4", @"State:/Network/Global/IPv6"]) {
        NSDictionary *state = [(NSDictionary *)SCDynamicStoreCopyValue(NULL, (CFStringRef)key) autorelease];
        NSString *service = state[@"PrimaryService"];
        if (service.length) return service;
    }
    return nil;
}

static NSString *proxyPath(NSString *service) {
    return [NSString stringWithFormat:@"/NetworkServices/%@/Proxies",service];
}

static NSDictionary *values(SCPreferencesRef prefs, NSString *service) {
    return (NSDictionary *)SCPreferencesPathGetValue(prefs,(CFStringRef)proxyPath(service));
}

static NSString *serviceName(SCPreferencesRef prefs, NSString *service) {
    NSDictionary *services = (NSDictionary *)SCPreferencesGetValue(prefs,kSCPrefNetworkServices);
    NSDictionary *info = services[service];
    return info ? (info[@"UserDefinedName"] ?: service) : nil;
}

char *bb_read(const char *identifier) {
    @autoreleasepool {
        NSString *primary = primaryService();
        NSString *sid = *identifier ? [NSString stringWithUTF8String:identifier] : primary;
        if (!sid) return NULL;
        SCPreferencesRef prefs = SCPreferencesCreate(NULL,CFSTR("Blackbird"),NULL);
        if (!prefs) return NULL;
        NSString *name = serviceName(prefs,sid);
        NSDictionary *effective = [(NSDictionary *)SCDynamicStoreCopyProxies(NULL) autorelease];
        NSDictionary *config = values(prefs,sid);
        NSDictionary *result = name ? @{@"ID":sid, @"Name":name, @"Primary":@([sid isEqual:primary]),
            @"Config":config ?: [NSNull null], @"Effective":effective ?: @{}} : nil;
        NSData *json = result && [NSJSONSerialization isValidJSONObject:result]
            ? [NSJSONSerialization dataWithJSONObject:result options:0 error:NULL] : nil;
        CFRelease(prefs);
        if (!json) return NULL;
        return strndup(json.bytes,json.length);
    }
}

// Check the preimage while holding macOS's preferences lock, including
// after any interactive authorization. Never run a shell as administrator.
static int changeLocked(SCPreferencesRef prefs, NSDictionary *change) {
    NSString *sid = change[@"ID"];
    if (!serviceName(prefs,sid)) return 2;
    if ([change[@"RequirePrimary"] boolValue]) {
        if (![sid isEqual:primaryService()]) return 2;
        NSDictionary *effective = [(NSDictionary *)SCDynamicStoreCopyProxies(NULL) autorelease] ?: @{};
        if (![effective isEqual:change[@"Effective"]]) return 2;
    }
    id current = values(prefs,sid) ?: [NSNull null];
    if (![current isEqual:change[@"Before"]]) return 2;
    id next = change[@"After"];
    CFStringRef path = (CFStringRef)proxyPath(sid);
    if (![current isEqual:next]) {
        Boolean ok = next == [NSNull null]
            ? SCPreferencesPathRemoveValue(prefs,path)
            : SCPreferencesPathSetValue(prefs,path,(CFDictionaryRef)next);
        if (!ok || !SCPreferencesCommitChanges(prefs)) return 3;
    }
    return 0;
}

int bb_change(const char *payload) {
    @autoreleasepool {
        NSData *json = [NSData dataWithBytes:payload length:strlen(payload)];
        NSDictionary *change = [NSJSONSerialization JSONObjectWithData:json options:0 error:NULL];
        if (![change isKindOfClass:[NSDictionary class]]) return 3;
        AuthorizationRef auth = NULL;
        SCPreferencesRef prefs;
        if (geteuid() == 0) {
            prefs = SCPreferencesCreate(NULL,CFSTR("Blackbird Proxy Helper"),NULL);
        } else {
            if (AuthorizationCreate(NULL,kAuthorizationEmptyEnvironment,kAuthorizationFlagDefaults,&auth) != errAuthorizationSuccess)
                return 1;
            prefs = SCPreferencesCreateWithAuthorization(NULL,CFSTR("Blackbird"),NULL,auth);
        }
        int result = 1;
        if (prefs) {
            if (SCPreferencesLock(prefs,FALSE)) {
                result = changeLocked(prefs,change);
                if (result == 0 && !SCPreferencesApplyChanges(prefs)) result = 4;
                SCPreferencesUnlock(prefs);
            } else if (SCError()==kSCStatusPrefsBusy) {
                result = 2;
            }
            CFRelease(prefs);
        }
        if (auth) AuthorizationFree(auth,kAuthorizationFlagDefaults);
        return result;
    }
}
