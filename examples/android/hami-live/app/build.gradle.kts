import java.net.URI

plugins {
    id("com.android.application")
}

val repository = rootProject.file("../../..")
val pages = layout.buildDirectory.dir("generated/hamiLiveAssets")

fun setting(property: String, variable: String): String =
    providers.gradleProperty(property).orElse(providers.environmentVariable(variable)).getOrElse("").trim()

// The address of the Hami Live server, the only setting that the app needs.
val apiOrigin = setting("hamiLiveApiOrigin", "HAMI_LIVE_API_ORIGIN").trimEnd('/')
val isPublicOrigin = Regex("https://[A-Za-z0-9.-]+(:[0-9]+)?").matches(apiOrigin)
// A debug build may use a server on the developer's computer (adb reverse).
val isLocalOrigin = Regex("http://localhost(:[0-9]+)?").matches(apiOrigin)
require(apiOrigin.isEmpty() || isPublicOrigin || isLocalOrigin) {
    "hamiLiveApiOrigin must be an https:// address without a path, or http://localhost:<port> for a debug build. It is: $apiOrigin"
}

val signingFile = setting("hamiLiveKeystore", "HAMI_LIVE_KEYSTORE")

android {
    namespace = "org.hamisystems.hamilive"
    compileSdk = 36
    buildFeatures { buildConfig = true }
    enableKotlin = false // the app is plain Java; this keeps 2 MB of library out of it

    defaultConfig {
        applicationId = "org.hamisystems.hamilive"
        minSdk = 26
        targetSdk = 36
        // Android installs an update only if this number is higher.
        versionCode = setting("hamiLiveVersionCode", "HAMI_LIVE_VERSION_CODE").ifEmpty { "10" }.toInt()
        versionName = "1.0.0-rc.1"
        buildConfigField("String", "HAMI_LIVE_API_ORIGIN", "\"$apiOrigin\"")
        manifestPlaceholders["appHost"] = if (isPublicOrigin) URI(apiOrigin).host else "localhost"
    }

    // Every update must be signed with the same key as the first installation.
    signingConfigs {
        if (signingFile.isNotEmpty()) {
            create("release") {
                storeFile = file(signingFile)
                storePassword = setting("hamiLiveKeystorePassword", "HAMI_LIVE_KEYSTORE_PASSWORD")
                keyAlias = setting("hamiLiveKeyAlias", "HAMI_LIVE_KEY_ALIAS")
                keyPassword = setting("hamiLiveKeyPassword", "HAMI_LIVE_KEY_PASSWORD")
            }
        }
    }

    buildTypes {
        release {
            isMinifyEnabled = false
            signingConfig = signingConfigs.findByName("release")
            vcsInfo.include = false
        }
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }

    // CI runs lintRelease as a step of its own.
    lint { checkReleaseBuilds = false }

    // The same source gives the same file.
    dependenciesInfo {
        includeInApk = false
        includeInBundle = false
    }

    // Only the built page. src/main/assets still has the page of the first
    // version, for a server of that version that runs from this folder.
    sourceSets.getByName("main").assets.directories.apply {
        clear()
        add(pages.get().asFile.path)
    }
}

// Exactly the packages of package-lock.json. If they are there already, the build needs no network.
val installPackages = tasks.register<Exec>("installPackages") {
    workingDir(rootProject.projectDir)
    commandLine("npm", "ci", "--no-audit", "--no-fund", "--prefer-offline")
    val locked = rootProject.file("package-lock.json")
    val installed = rootProject.file("node_modules/esbuild/package.json")
    onlyIf {
        val version = Regex("\"node_modules/esbuild\": \\{\\s*\"version\": \"([^\"]+)\"").find(locked.readText())!!.groupValues[1]
        !installed.exists() || !installed.readText().contains("\"version\": \"$version\"")
    }
}

// The page and the browser SDK of this repository become one file.
val buildPages = tasks.register<Exec>("buildPages") {
    dependsOn(installPackages)
    workingDir(rootProject.projectDir)
    commandLine("npm", "run", "build")
    inputs.dir(rootProject.file("web"))
    inputs.dir(File(repository, "sdk/web"))
    inputs.files(rootProject.file("package.json"), File(repository, "package.json"))
    outputs.dir(pages)
}

val checkReleaseOrigin = tasks.register("checkReleaseOrigin") {
    val valid = isPublicOrigin
    doLast {
        if (!valid) throw GradleException("A release build needs the server's address: -PhamiLiveApiOrigin=https://live.example.com")
    }
}

tasks.named("preBuild") { dependsOn(buildPages) }
tasks.matching { it.name == "preReleaseBuild" }.configureEach { dependsOn(checkReleaseOrigin) }
