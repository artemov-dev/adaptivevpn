#include <android/multinetwork.h>
#include <netinet/in.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>
#include "_cgo_export.h"

JNIEXPORT jstring JNICALL
Java_dev_adaptivevpn_client_ProfileStore_enrollNative(
        JNIEnv *env, jclass type, jstring invitation, jstring storage) {
    (void)type;
    const char *link = (*env)->GetStringUTFChars(env, invitation, NULL);
    if (!link) return NULL;
    const char *dir = (*env)->GetStringUTFChars(env, storage, NULL);
    char *result = NULL;
    if (dir) {
        result = AvpEnroll((char *)link, (char *)dir);
        (*env)->ReleaseStringUTFChars(env, storage, dir);
    }
    (*env)->ReleaseStringUTFChars(env, invitation, link);
    jstring text = result ? (*env)->NewStringUTF(env, result) : NULL;
    free(result);
    return text;
}

static JNIEnv *get_env(struct avp_callbacks *callbacks, int *attached) {
    JavaVM *vm = callbacks->vm;
    JNIEnv *env = NULL;
    jint result = (*vm)->GetEnv(vm, (void **)&env, JNI_VERSION_1_6);
    *attached = 0;
    if (result == JNI_EDETACHED) {
        if ((*vm)->AttachCurrentThread(vm, &env, NULL) != JNI_OK) {
            return NULL;
        }
        *attached = 1;
    } else if (result != JNI_OK) {
        return NULL;
    }
    return env;
}

static int finish_call(struct avp_callbacks *callbacks, JNIEnv *env, int attached) {
    int ok = !(*env)->ExceptionCheck(env);
    if (!ok) {
        (*env)->ExceptionClear(env);
    }
    if (attached) {
        (*callbacks->vm)->DetachCurrentThread(callbacks->vm);
    }
    return ok;
}

int avp_protect(struct avp_callbacks *callbacks, int fd, jlong network) {
    int attached;
    JNIEnv *env = get_env(callbacks, &attached);
    if (!env) return 0;
    jint result = (*env)->CallIntMethod(env, callbacks->service, callbacks->protect, (jint)fd, network);
    return finish_call(callbacks, env, attached) ? result : 0;
}

int avp_resolve_ipv4(uint64_t network, const char *host, unsigned char *address) {
    struct addrinfo hints = { .ai_family = AF_INET, .ai_socktype = SOCK_DGRAM };
    struct addrinfo *result = NULL;
    int status = android_getaddrinfofornetwork(network, host, NULL, &hints, &result);
    if (status != 0) return status;
    const struct sockaddr_in *ipv4 = (const struct sockaddr_in *)result->ai_addr;
    memcpy(address, &ipv4->sin_addr, sizeof(ipv4->sin_addr));
    freeaddrinfo(result);
    return 0;
}

int avp_establish(struct avp_callbacks *callbacks, const char *settings, jlong network) {
    int attached;
    JNIEnv *env = get_env(callbacks, &attached);
    if (!env) return -1;
    jstring text = (*env)->NewStringUTF(env, settings);
    jint fd = -1;
    if (text) {
        fd = (*env)->CallIntMethod(env, callbacks->service, callbacks->establish, text, network);
        (*env)->DeleteLocalRef(env, text);
    }
    return finish_call(callbacks, env, attached) ? fd : -1;
}

int avp_connected(struct avp_callbacks *callbacks, jlong revision, int cached) {
    int attached;
    JNIEnv *env = get_env(callbacks, &attached);
    if (!env) return 0;
    (*env)->CallVoidMethod(env, callbacks->service, callbacks->connected, revision, cached ? JNI_TRUE : JNI_FALSE);
    return finish_call(callbacks, env, attached);
}

int avp_await_networks(struct avp_callbacks *callbacks, jlong revision, jlong **values) {
    int attached;
    JNIEnv *env = get_env(callbacks, &attached);
    if (!env) return -1;
    jlongArray array = (*env)->CallObjectMethod(env, callbacks->service, callbacks->await_networks, revision);
    int count = -1;
    jlong *copy = NULL;
    if (array) {
        count = (*env)->GetArrayLength(env, array);
        if (count > 0) {
            copy = malloc((size_t)count * sizeof(*copy));
            if (copy) {
                (*env)->GetLongArrayRegion(env, array, 0, count, copy);
            } else {
                count = -1;
            }
        }
        (*env)->DeleteLocalRef(env, array);
    }
    if (!finish_call(callbacks, env, attached)) {
        free(copy);
        return -1;
    }
    *values = copy;
    return count;
}

int avp_update_network(struct avp_callbacks *callbacks, jlong handle) {
    int attached;
    JNIEnv *env = get_env(callbacks, &attached);
    if (!env) return 0;
    jboolean result = (*env)->CallBooleanMethod(env, callbacks->service, callbacks->update_network, handle);
    return finish_call(callbacks, env, attached) && result;
}

void avp_request_cellular(struct avp_callbacks *callbacks, int needed) {
    int attached;
    JNIEnv *env = get_env(callbacks, &attached);
    if (!env) return;
    (*env)->CallVoidMethod(env, callbacks->service, callbacks->request_cellular, needed ? JNI_TRUE : JNI_FALSE);
    finish_call(callbacks, env, attached);
}

void avp_reconnecting(struct avp_callbacks *callbacks) {
    int attached;
    JNIEnv *env = get_env(callbacks, &attached);
    if (!env) return;
    (*env)->CallVoidMethod(env, callbacks->service, callbacks->reconnecting);
    finish_call(callbacks, env, attached);
}

void avp_policy_updated(struct avp_callbacks *callbacks, jlong revision, int failed) {
    int attached;
    JNIEnv *env = get_env(callbacks, &attached);
    if (!env) return;
    (*env)->CallVoidMethod(env, callbacks->service, callbacks->policy_updated, revision, failed ? JNI_TRUE : JNI_FALSE);
    finish_call(callbacks, env, attached);
}

JNIEXPORT jstring JNICALL
Java_dev_adaptivevpn_client_VpnClientService_runNative(
        JNIEnv *env, jobject service, jstring profile_path, jstring cache_path, jint stop_fd) {
    struct avp_callbacks callbacks = {0};
    if ((*env)->GetJavaVM(env, &callbacks.vm) != JNI_OK) {
        close(stop_fd);
        return (*env)->NewStringUTF(env, "Cannot access the Android VM");
    }
    jclass type = (*env)->GetObjectClass(env, service);
    if (!type) {
        close(stop_fd);
        return NULL;
    }
    callbacks.protect = (*env)->GetMethodID(env, type, "protectSocket", "(IJ)I");
    if (callbacks.protect) {
        callbacks.establish = (*env)->GetMethodID(env, type, "establishTunnel", "(Ljava/lang/String;J)I");
    }
    if (callbacks.establish) {
        callbacks.connected = (*env)->GetMethodID(env, type, "connected", "(JZ)V");
    }
    if (callbacks.connected) {
        callbacks.await_networks = (*env)->GetMethodID(env, type, "awaitNetworks", "(J)[J");
    }
    if (callbacks.await_networks) {
        callbacks.update_network = (*env)->GetMethodID(env, type, "updateTunnelNetwork", "(J)Z");
    }
    if (callbacks.update_network) {
        callbacks.request_cellular = (*env)->GetMethodID(env, type, "requestCellular", "(Z)V");
    }
    if (callbacks.request_cellular) {
        callbacks.reconnecting = (*env)->GetMethodID(env, type, "reconnecting", "()V");
    }
    if (callbacks.reconnecting) {
        callbacks.policy_updated = (*env)->GetMethodID(env, type, "policyUpdated", "(JZ)V");
    }
    (*env)->DeleteLocalRef(env, type);
    if (!callbacks.policy_updated) {
        close(stop_fd);
        return NULL;
    }
    callbacks.service = (*env)->NewGlobalRef(env, service);
    if (!callbacks.service) {
        close(stop_fd);
        return NULL;
    }
    const char *profile = (*env)->GetStringUTFChars(env, profile_path, NULL);
    const char *cache = profile ? (*env)->GetStringUTFChars(env, cache_path, NULL) : NULL;
    char *message = NULL;
    if (cache) {
        message = AvpRun(&callbacks, (char *)profile, (char *)cache, stop_fd);
        (*env)->ReleaseStringUTFChars(env, cache_path, cache);
    } else {
        close(stop_fd);
    }
    if (profile) {
        (*env)->ReleaseStringUTFChars(env, profile_path, profile);
    }
    (*env)->DeleteGlobalRef(env, callbacks.service);
    jstring error = message ? (*env)->NewStringUTF(env, message) : NULL;
    free(message);
    return error;
}
