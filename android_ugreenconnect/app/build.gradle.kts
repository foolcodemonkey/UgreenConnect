plugins {
    alias(libs.plugins.androidApplication)
    alias(libs.plugins.jetbrainsKotlinAndroid)
}

val ugreenConnectAndroidOutputDir = file("../../../output/release/android")
val ugreenConnectAndroidRuntimeOutputDir = file("../../../output/release/android-native-runtime")
val ugreenConnectAndroidBuildScriptPs1 = file("../../build-android-arm64.ps1")
val ugreenConnectAndroidBuildScriptSh = file("../../build-android-arm64.sh")
val ugreenConnectAndroidRuntimeBuildScriptPs1 = file("../../build-android-runtime-arm64.ps1")
val ugreenConnectAndroidRuntimeBuildScriptSh = file("../../build-android-runtime-arm64.sh")
val ugreenConnectUseDebugSigning = providers.gradleProperty("ugreenconnect.useDebugSigning")
    .map(String::toBoolean)
    .orElse(false)
val ugreenConnectIncludeNativeRuntime = providers.gradleProperty("ugreenconnect.includeNativeRuntime")
    .map(String::toBoolean)
    .orElse(true)

val syncUgreenConnectAndroidArtifacts by tasks.registering(Exec::class) {
    group = "build"
    description = "Build UgreenConnect Android Host/Core artifacts before packaging the APK."

    inputs.files(ugreenConnectAndroidBuildScriptPs1, ugreenConnectAndroidBuildScriptSh)
    inputs.dir(file("../../UgreenConnectCore"))
    inputs.dir(file("../../UgreenConnectHost"))
    inputs.dir(file("src/main/assets"))
    outputs.dir(ugreenConnectAndroidOutputDir)

    if (System.getProperty("os.name").startsWith("Windows", ignoreCase = true)) {
        commandLine(
            "powershell",
            "-ExecutionPolicy",
            "Bypass",
            "-File",
            ugreenConnectAndroidBuildScriptPs1.absolutePath,
            "-PrepareOnly",
            "-OutputDir",
            ugreenConnectAndroidOutputDir.absolutePath
        )
    } else {
        commandLine(
            "bash",
            ugreenConnectAndroidBuildScriptSh.absolutePath,
            "--prepare-only",
            ugreenConnectAndroidOutputDir.absolutePath
        )
    }
}

val pruneLegacyNativeRuntimeArtifact by tasks.registering(Delete::class) {
    delete(
        File(ugreenConnectAndroidOutputDir, "jniLibs/arm64-v8a/libugreenconnect_runtime.so"),
        File(ugreenConnectAndroidOutputDir, "jniLibs/arm64-v8a/libugreenconnect_runtime.h")
    )
}

val syncUgreenConnectAndroidRuntimeArtifact by tasks.registering(Exec::class) {
    group = "build"
    description = "Build libugreenconnect_runtime.so for the Android native runtime backend."
    enabled = ugreenConnectIncludeNativeRuntime.get()

    inputs.files(ugreenConnectAndroidRuntimeBuildScriptPs1, ugreenConnectAndroidRuntimeBuildScriptSh)
    inputs.dir(file("../../UgreenConnectAndroidRuntime"))
    inputs.dir(file("../../UgreenConnectHost"))
    inputs.dir(file("../../UgreenConnectRuntimeContract"))
    outputs.file(File(ugreenConnectAndroidRuntimeOutputDir, "jniLibs/arm64-v8a/libugreenconnect_runtime.so"))

    if (System.getProperty("os.name").startsWith("Windows", ignoreCase = true)) {
        commandLine(
            "powershell",
            "-ExecutionPolicy",
            "Bypass",
            "-File",
            ugreenConnectAndroidRuntimeBuildScriptPs1.absolutePath,
            "-OutputDir",
            ugreenConnectAndroidRuntimeOutputDir.absolutePath,
            "-RuntimeSource",
            "Host"
        )
    } else {
        commandLine(
            "bash",
            ugreenConnectAndroidRuntimeBuildScriptSh.absolutePath,
            ugreenConnectAndroidRuntimeOutputDir.absolutePath,
            "Host"
        )
    }
}

android {
    namespace = "com.oceanbluecloud.ugreenconnect"
    compileSdk = 34

    defaultConfig {
        applicationId = "com.oceanbluecloud.ugreenconnect"
        minSdk = 24
        targetSdk = 34
        versionCode = 1
        versionName = "1.0"

        testInstrumentationRunner = "androidx.test.runner.AndroidJUnitRunner"
        ndk {
            abiFilters += listOf("arm64-v8a")
        }
        vectorDrawables {
            useSupportLibrary = true
        }
        buildConfigField(
            "boolean",
            "UGREENCONNECT_ENABLE_NATIVE_RUNTIME",
            "true"
        )
    }

    buildTypes {
        release {
            isMinifyEnabled = false
            if (ugreenConnectUseDebugSigning.get()) {
                signingConfig = signingConfigs.getByName("debug")
            }
            proguardFiles(
                getDefaultProguardFile("proguard-android-optimize.txt"),
                "proguard-rules.pro"
            )
        }
    }
    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_1_8
        targetCompatibility = JavaVersion.VERSION_1_8
    }
    kotlinOptions {
        jvmTarget = "1.8"
    }
    buildFeatures {
        compose = true
        buildConfig = true
    }
    composeOptions {
        kotlinCompilerExtensionVersion = "1.5.1"
    }
    packaging {
        jniLibs {
            useLegacyPackaging = true
        }
        resources {
            excludes += "/META-INF/{AL2.0,LGPL2.1}"
        }
    }

    sourceSets {
        getByName("main") {
            jniLibs.setSrcDirs(listOf(File(ugreenConnectAndroidRuntimeOutputDir, "jniLibs")))
            assets.setSrcDirs(listOf(File(ugreenConnectAndroidOutputDir, "assets")))
        }
    }
}

tasks.named("preBuild") {
    dependsOn(pruneLegacyNativeRuntimeArtifact)
    dependsOn(syncUgreenConnectAndroidArtifacts)
    if (ugreenConnectIncludeNativeRuntime.get()) {
        dependsOn(syncUgreenConnectAndroidRuntimeArtifact)
    }
}

dependencies {

    implementation(libs.androidx.core.ktx)
    implementation(libs.androidx.lifecycle.runtime.ktx)
    implementation(libs.androidx.activity.compose)
    implementation(libs.androidx.appcompat)
    implementation(libs.androidx.core.splashscreen)
    implementation(platform(libs.androidx.compose.bom))
    implementation(libs.androidx.ui)
    implementation(libs.androidx.ui.graphics)
    implementation(libs.androidx.ui.tooling.preview)
    implementation(libs.androidx.material3)
    implementation(libs.mmkv)
    implementation(libs.klog)
    implementation(libs.fastjson)
    implementation(libs.hutool.crypto)
    implementation(libs.okhttp)
    implementation(libs.okhttp.logging)
    implementation(libs.okhttp.urlconnection)
    implementation(libs.kotlinx.coroutines.android)
    testImplementation(libs.junit)
    androidTestImplementation(libs.androidx.junit)
    androidTestImplementation(libs.androidx.espresso.core)
    androidTestImplementation(platform(libs.androidx.compose.bom))
    androidTestImplementation(libs.androidx.ui.test.junit4)
    debugImplementation(libs.androidx.ui.tooling)
    debugImplementation(libs.androidx.ui.test.manifest)
}
