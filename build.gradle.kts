import java.io.File

buildscript {
    repositories {
        mavenCentral()
    }
    dependencies {
        classpath("org.commonmark:commonmark:0.22.0")
    }
}

plugins {
    id("java")
    id("org.jetbrains.intellij.platform") version "2.16.0"
}

group = "com.deploymenthost"
version = "26.12.2"

val userProfile = System.getenv("USERPROFILE") ?: System.getProperty("user.home")
val localProjectBuildRoot = file("$userProfile/ceres-assistant-build - Push & Pull")
layout.buildDirectory.set(localProjectBuildRoot.resolve("jetbrains"))

java {
    toolchain {
        languageVersion.set(JavaLanguageVersion.of(25))
    }
}

repositories {
    mavenCentral()
    intellijPlatform {
        defaultRepositories()
    }
}

dependencies {
    intellijPlatform {
        local(providers.environmentVariable("WEBSTORM_HOME"))
    }
}

val marketplaceReadme = providers.fileContents(layout.projectDirectory.file("README.md")).asText

intellijPlatform {
    buildSearchableOptions = true
    sandboxContainer.set(localProjectBuildRoot.resolve("sandbox"))

    pluginConfiguration {
        name = "Push & Pull: FTP & SFTP File Transfer"
        version = project.version.toString()
        description = marketplaceReadme.map { markdown ->
            val document = org.commonmark.parser.Parser.builder().build().parse(markdown)
            org.commonmark.renderer.html.HtmlRenderer.builder().build().render(document)
        }

        ideaVersion {
            sinceBuild = "243"
        }
    }
}

val ignoreFile = layout.projectDirectory.file(".vscodeignore")
val ignoreRules = providers.fileContents(ignoreFile).asText.get()
    .lineSequence()
    .map { it.trim() }
    .filter { it.isNotEmpty() && !it.startsWith("#") }
    .toList()

sourceSets.main {
    resources.exclude { entry ->
        if (entry.isDirectory) return@exclude false
        val sourcePath = entry.file.relativeTo(projectDir).path
        val rule = ignoreRules.lastOrNull {
            val pattern = it.removePrefix("!").removePrefix("/")
                .replace('/', File.separatorChar)
            org.apache.tools.ant.types.selectors.SelectorUtils.matchPath(pattern, sourcePath, false)
        }
        rule != null && !rule.startsWith("!")
    }
}

tasks {
    processResources {
        includeEmptyDirs = false
        inputs.file(ignoreFile)
    }

    withType<JavaCompile> {
        options.release.set(21)
    }
}
