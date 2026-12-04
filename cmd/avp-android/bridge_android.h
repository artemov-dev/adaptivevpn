#include <jni.h>

struct avp_callbacks {
    JavaVM *vm;
    jobject service;
    jmethodID protect;
    jmethodID establish;
    jmethodID connected;
    jmethodID network;
    jmethodID reconnecting;
    jmethodID policy_updated;
};

int avp_protect(struct avp_callbacks *callbacks, int fd, jlong network);
int avp_establish(struct avp_callbacks *callbacks, const char *settings, jlong network);
int avp_connected(struct avp_callbacks *callbacks, jlong revision, int cached);
jlong avp_network(struct avp_callbacks *callbacks);
void avp_reconnecting(struct avp_callbacks *callbacks);
void avp_policy_updated(struct avp_callbacks *callbacks, jlong revision, int failed);
