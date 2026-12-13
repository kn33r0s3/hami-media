plugins {
    id("com.android.application")
}

val frontendProjectDir = rootProject.projectDir
val generatedHamiAssets = layout.buildDirectory.dir("generated/hamiSdkAssets")
val configuredHamiLiveApiOrigin = providers.gradleProperty("hamiLiveApiOrigin")
    .orElse(providers.environmentVariable("HAMI_LIVE_API_ORIGIN"))
    .getOrElse("")
    .trim()
    .trimEnd('/')
val escapedHamiLiveApiOrigin = configuredHamiLiveApiOrigin
    .replace("\\", "\\\\")
    .replace("\"", "\\\"")

val verifyHamiFrontend = tasks.register<Exec>("verifyHamiFrontend") {
    workingDir(frontendProjectDir)
    commandLine("npm", "run", "check")
    inputs.file(frontendProjectDir.resolve("package.json"))
    inputs.file(frontendProjectDir.resolve("scripts/check-frontend.mjs"))
    inputs.file(frontendProjectDir.resolve("app/src/main/assets/index.html"))
    inputs.file(frontendProjectDir.resolve("app/src/main/js/hami-live-entry.js"))
}

val installHamiClientPackage = tasks.register<Exec>("installHamiClientPackage") {
    workingDir(frontendProjectDir)
    commandLine("npm", "install", "--no-audit", "--no-fund", "--package-lock=false")
    inputs.file(frontendProjectDir.resolve("package.json"))
    inputs.file(rootProject.file("../../../package.json"))
    inputs.files(fileTree(rootProject.file("../../../sdk/web")))
    outputs.dir(frontendProjectDir.resolve("node_modules"))
}

val bundleHamiClientPackage = tasks.register<Exec>("bundleHamiClientPackage") {
    dependsOn(verifyHamiFrontend, installHamiClientPackage)
    workingDir(frontendProjectDir)
    inputs.file(frontendProjectDir.resolve("app/src/main/js/hami-live-entry.js"))
    inputs.file(frontendProjectDir.resolve("package.json"))
    outputs.file(generatedHamiAssets.map { it.file("hami-live-sdk.js") })
    doFirst { generatedHamiAssets.get().asFile.mkdirs() }
    commandLine("npm", "run", "build")
}

android {
    buildFeatures { buildConfig = true }

    namespace = "org.hamisystems.hamilive"
    compileSdk = 36

    defaultConfig {
        applicationId = "org.hamisystems.hamilive"
        minSdk = 26
        targetSdk = 36
        versionCode = 3
        versionName = "0.5.0"
        buildConfigField("String", "HAMI_LIVE_API_ORIGIN", "\"$escapedHamiLiveApiOrigin\"")
    }

    // The package bundle is generated before preBuild; register the concrete directory
    // because AGP 9.5 no longer accepts Provider<Directory> in SourceSet.srcDir().
    sourceSets.getByName("main").assets.srcDir(generatedHamiAssets.get().asFile)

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
    dependsOn(bundleHamiClientPackage)
}
