#include <jni.h>

struct avp_callbacks {
    JavaVM *vm;
    jobject service;
    jmethodID protect;
    jmethodID establish;
    jmethodID connected;
};

int avp_protect(struct avp_callbacks *callbacks, int fd);
int avp_establish(struct avp_callbacks *callbacks, const char *settings);
int avp_connected(struct avp_callbacks *callbacks, jlong revision, int cached);
