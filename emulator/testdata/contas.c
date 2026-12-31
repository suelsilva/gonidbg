// What the library of CONTAS.md asks of Java and of the system.
//
//	aarch64-linux-android23-clang -shared -fPIC -O2 -s -o contas.so contas.c
#include <jni.h>
#include <stdio.h>
#include <sys/system_properties.h>

static jobject service(JNIEnv* env, jobject ctx, const char* name) {
    jclass c = (*env)->GetObjectClass(env, ctx);
    jmethodID get = (*env)->GetMethodID(env, c, "getSystemService", "(Ljava/lang/String;)Ljava/lang/Object;");
    return (*env)->CallObjectMethod(env, ctx, get, (*env)->NewStringUTF(env, name));
}

// The Android ID, the operator, how full the battery is and the model.
JNIEXPORT jstring JNICALL Java_com_exemplo_Lib_info(JNIEnv* env, jclass self, jobject ctx) {
    jclass c = (*env)->FindClass(env, "android/provider/Settings$Secure");
    jmethodID m = (*env)->GetStaticMethodID(env, c, "getString", "(Landroid/content/ContentResolver;Ljava/lang/String;)Ljava/lang/String;");
    jmethodID r = (*env)->GetMethodID(env, (*env)->GetObjectClass(env, ctx), "getContentResolver", "()Landroid/content/ContentResolver;");
    jstring id = (*env)->CallStaticObjectMethod(env, c, m, (*env)->CallObjectMethod(env, ctx, r), (*env)->NewStringUTF(env, "android_id"));

    jobject phone = service(env, ctx, "phone");
    c = (*env)->FindClass(env, "android/telephony/TelephonyManager");
    jstring operator = (*env)->CallObjectMethod(env, phone, (*env)->GetMethodID(env, c, "getSimOperatorName", "()Ljava/lang/String;"));

    jobject battery = service(env, ctx, "batterymanager");
    c = (*env)->FindClass(env, "android/os/BatteryManager");
    jint level = (*env)->CallIntMethod(env, battery, (*env)->GetMethodID(env, c, "getIntProperty", "(I)I"), 4);

    char model[PROP_VALUE_MAX] = "", text[256];
    __system_property_get("ro.product.model", model);
    const char* a = id ? (*env)->GetStringUTFChars(env, id, NULL) : "nada";
    const char* b = operator ? (*env)->GetStringUTFChars(env, operator, NULL) : "nada";
    snprintf(text, sizeof text, "%s, %s, %d%%, %s", a, b, level, model);
    return (*env)->NewStringUTF(env, text);
}

// What only the application has.
JNIEXPORT jstring JNICALL Java_com_exemplo_Lib_token(JNIEnv* env, jclass self) {
    jclass c = (*env)->FindClass(env, "com/exemplo/Sessao");
    jstring s = (*env)->CallStaticObjectMethod(env, c, (*env)->GetStaticMethodID(env, c, "token", "()Ljava/lang/String;"));
    return s ? s : (*env)->NewStringUTF(env, "sem resposta");
}
