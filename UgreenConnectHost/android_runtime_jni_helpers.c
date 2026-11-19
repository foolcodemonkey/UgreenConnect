//go:build android && cgo

#include "android_runtime_jni_helpers.h"

#include <stdlib.h>
#include <string.h>

char* ugreenconnect_jstring_to_c(JNIEnv* env, jstring value) {
	if (value == NULL) {
		return NULL;
	}
	const char* chars = (*env)->GetStringUTFChars(env, value, NULL);
	if (chars == NULL) {
		return NULL;
	}
	char* copy = strdup(chars);
	(*env)->ReleaseStringUTFChars(env, value, chars);
	return copy;
}

jstring ugreenconnect_c_to_jstring(JNIEnv* env, const char* value) {
	if (value == NULL) {
		value = "";
	}
	return (*env)->NewStringUTF(env, value);
}
