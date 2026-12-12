plugins {
    id("com.android.application")
}

// Build the mobile app against the repository's real HamiClient source.
// Do not vendor or fork another copy of the media SDK into this project.
val generatedHamiAssets = layout.buildDirectory.dir("generated/hamiSdkAssets")
val syncHamiSdkAssets = tasks.register<Copy>("syncHamiSdkAssets") {
    from(rootProject.file("../../../sdk/web/hami.js"))
    into(generatedHamiAssets)
}

android {
    namespace = "org.hamisystems.hamilive"
    compileSdk = 36

    defaultConfig {
        applicationId = "org.hamisystems.hamilive"
        minSdk = 26
        targetSdk = 36
        versionCode = 1
        versionName = "0.2.0"
    }

    sourceSets.getByName("main").assets.srcDir(generatedHamiAssets)

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }

    buildTypes {
        release {
            isMinifyEnabled = false
        }
    }
}

tasks.named("preBuild").configure {
    dependsOn(syncHamiSdkAssets)
}
