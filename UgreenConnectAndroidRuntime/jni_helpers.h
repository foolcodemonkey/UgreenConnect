#pragma once

#include <jni.h>

char* ugreenconnect_jstring_to_c(JNIEnv* env, jstring value);
jstring ugreenconnect_c_to_jstring(JNIEnv* env, const char* value);
