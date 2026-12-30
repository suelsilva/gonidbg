// Biblioteca de teste: pergunta ao aparelho pelos sensores e pela tela, pelas funções do NDK.
//
// Refazer: aarch64-linux-android30-clang -shared -fPIC -O1 -o sensors.so sensors.c -landroid
// Em 32 bits, em arm32/: o mesmo com armv7a-linux-androideabi30-clang -mthumb no lugar do compilador.
#include <android/configuration.h>
#include <android/looper.h>
#include <android/sensor.h>
#include <stdlib.h>

int ask(void) {
    ASensorManager* m = ASensorManager_getInstanceForPackage("com.example");
    ASensorList list;
    int n = ASensorManager_getSensorList(m, &list), sum = 0;
    for (int i = 0; i < n; i++) sum += ASensor_getType(list[i]) + (ASensor_getName(list[i])[0] == 'x');
    const ASensor* s = ASensorManager_getDefaultSensor(m, ASENSOR_TYPE_ACCELEROMETER);
    sum += ASensor_getResolution(s) > 1;
    sum += ASensorManager_getDefaultSensor(m, ASENSOR_TYPE_HEART_RATE) != NULL;
    ASensorEventQueue* q = ASensorManager_createEventQueue(m, ALooper_prepare(1), 3, NULL, NULL);
    ASensorEventQueue_registerSensor(q, s, 20000, 0);
    ASensorEventQueue_enableSensor(q, ASensorManager_getDefaultSensor(m, ASENSOR_TYPE_LIGHT));
    ALooper_pollOnce(1000, NULL, NULL, NULL);
    ASensorEvent e[8];
    sum += ASensorEventQueue_getEvents(q, e, 8);
    AConfiguration* c = AConfiguration_new();
    AConfiguration_fromAssetManager(c, NULL);
    char language[2];
    AConfiguration_getLanguage(c, language);
    return sum + AConfiguration_getDensity(c) + language[0];
}
