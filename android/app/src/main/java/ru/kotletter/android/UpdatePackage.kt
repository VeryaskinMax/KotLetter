package ru.kotletter.android

import android.content.Context
import android.content.Intent
import android.content.pm.ApplicationInfo
import android.content.pm.PackageInfo
import android.content.pm.PackageManager
import android.os.Build
import androidx.core.content.FileProvider
import java.io.File
import java.security.MessageDigest

class UpdateProvider : FileProvider()

internal object UpdatePackage {
    private const val PACKAGE = "ru.kotletter.android"
    private const val CERT = "2f677f7d7e6167b121f0b10f7f639c123f9a1009359f651f90a0bb355bde5056"

    @Suppress("DEPRECATION")
    private val signatureFlags get() = if (Build.VERSION.SDK_INT >= 28)
        PackageManager.GET_SIGNING_CERTIFICATES else PackageManager.GET_SIGNATURES

    @Suppress("DEPRECATION")
    private fun PackageInfo.signedForRelease(): Boolean {
        val signatures = if (Build.VERSION.SDK_INT >= 28) signingInfo?.apkContentsSigners else this.signatures
        val signer = signatures?.singleOrNull() ?: return false
        return packageName == PACKAGE && MessageDigest.getInstance("SHA-256")
            .digest(signer.toByteArray()).hex() == CERT
    }

    private fun ByteArray.hex() = joinToString("") { "%02x".format(it) }

    @Suppress("DEPRECATION")
    fun supported(context: Context): Boolean = BuildConfig.BUILD_TYPE == "release" && runCatching {
        context.packageManager.getPackageInfo(context.packageName, signatureFlags).signedForRelease()
    }.getOrDefault(false)

    // Treat GitHub metadata and the cache as untrusted. Check the actual APK again
    // immediately before handing it to Android, including after a permission prompt.
    @Suppress("DEPRECATION")
    fun verify(context: Context, apk: File, release: AndroidRelease) {
        if (!supported(context) || !GitHubUpdates.validFor(release, BuildConfig.VERSION_NAME) ||
            !apk.isFile || apk.length() != release.size) throw InvalidUpdate()
        val hash = MessageDigest.getInstance("SHA-256")
        apk.inputStream().buffered().use { input ->
            val buf = ByteArray(65536)
            while (true) {
                val n = input.read(buf)
                if (n < 0) break
                hash.update(buf, 0, n)
            }
        }
        if (hash.digest().hex() != release.sha256) throw InvalidUpdate()
        val info = context.packageManager.getPackageArchiveInfo(apk.absolutePath, signatureFlags)
            ?: throw InvalidUpdate()
        val code = if (Build.VERSION.SDK_INT >= 28) info.longVersionCode else info.versionCode.toLong()
        val flags = info.applicationInfo?.flags ?: throw InvalidUpdate()
        if (!info.signedForRelease() || info.versionName != release.version ||
            code <= BuildConfig.VERSION_CODE || flags and (ApplicationInfo.FLAG_DEBUGGABLE or
                ApplicationInfo.FLAG_TEST_ONLY) != 0) throw InvalidUpdate()
    }

    @Suppress("DEPRECATION")
    fun installer(context: Context, apk: File): Intent {
        val uri = FileProvider.getUriForFile(context, "${context.packageName}.updates", apk)
        val intent = Intent(Intent.ACTION_VIEW)
            .setDataAndType(uri, "application/vnd.android.package-archive")
            .addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
        val pm = context.packageManager
        val handler = pm.queryIntentActivities(intent, PackageManager.MATCH_DEFAULT_ONLY or
            PackageManager.MATCH_SYSTEM_ONLY).firstOrNull { it.activityInfo.exported }
            ?: throw android.content.ActivityNotFoundException()
        return intent.setClassName(handler.activityInfo.packageName, handler.activityInfo.name)
    }
}
