// Process-wide handles: the application context and the stores that iOS
// keeps in UserDefaults and the Keychain.

package me.yetone.alma.support

import android.annotation.SuppressLint
import android.content.Context
import android.content.SharedPreferences
import android.os.Build
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.util.Base64
import me.yetone.alma.BuildConfig
import java.security.KeyStore
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

@SuppressLint("StaticFieldLeak")
object Platform {
    lateinit var context: Context
        private set

    fun init(c: Context) {
        context = c.applicationContext
    }

    val versionString: String get() = "${BuildConfig.VERSION_NAME} (${BuildConfig.VERSION_CODE})"
    val versionCode: Long get() = BuildConfig.VERSION_CODE.toLong()
    val deviceName: String get() = Build.MODEL ?: "Android"
}

/** UserDefaults.standard. */
object Defaults {
    private val prefs: SharedPreferences by lazy { Platform.context.getSharedPreferences("defaults", Context.MODE_PRIVATE) }

    fun string(key: String): String? = prefs.getString(key, null)
    fun set(key: String, value: String?) = prefs.edit().apply { if (value == null) remove(key) else putString(key, value) }.apply()
    fun bool(key: String, unset: Boolean = false): Boolean = prefs.getBoolean(key, unset)
    fun set(key: String, value: Boolean) = prefs.edit().putBoolean(key, value).apply()
    fun double(key: String): Double? = if (prefs.contains(key)) Double.fromBits(prefs.getLong(key, 0)) else null
    fun set(key: String, value: Double?) = prefs.edit().apply { if (value == null) remove(key) else putLong(key, value.toRawBits()) }.apply()
    fun json(key: String): JsonValue? = string(key)?.let { JsonValue.parse(it) }
    fun setJson(key: String, value: JsonValue?) = set(key, value?.text)
    fun stringList(key: String): List<String>? = json(key)?.array?.mapNotNull { it.string }
    fun setStringList(key: String, value: List<String>?) = setJson(key, value?.let { JsonValue.wrap(it) })
    fun remove(key: String) = prefs.edit().remove(key).apply()
    fun contains(key: String) = prefs.contains(key)
}

/** The Keychain: values sealed with an Android Keystore AES key. */
object Keychain {
    private const val ALIAS = "alma.keychain"
    private val prefs: SharedPreferences by lazy { Platform.context.getSharedPreferences("keychain", Context.MODE_PRIVATE) }

    private fun key(): SecretKey {
        val ks = KeyStore.getInstance("AndroidKeyStore").apply { load(null) }
        (ks.getKey(ALIAS, null) as? SecretKey)?.let { return it }
        val gen = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, "AndroidKeyStore")
        gen.init(
            KeyGenParameterSpec.Builder(ALIAS, KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT)
                .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
                .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
                .setKeySize(256)
                .build()
        )
        return gen.generateKey()
    }

    fun get(account: String): String? {
        val stored = prefs.getString(account, null) ?: return null
        return try {
            val raw = Base64.decode(stored, Base64.NO_WRAP)
            val c = Cipher.getInstance("AES/GCM/NoPadding")
            c.init(Cipher.DECRYPT_MODE, key(), GCMParameterSpec(128, raw, 0, 12))
            String(c.doFinal(raw, 12, raw.size - 12), Charsets.UTF_8)
        } catch (t: Throwable) {
            Log.app.error("keychain read failed: ${t.message}")
            null
        }
    }

    fun set(value: String, account: String) {
        val c = Cipher.getInstance("AES/GCM/NoPadding")
        c.init(Cipher.ENCRYPT_MODE, key())
        val sealed = c.iv + c.doFinal(value.toByteArray(Charsets.UTF_8))
        prefs.edit().putString(account, Base64.encodeToString(sealed, Base64.NO_WRAP)).apply()
    }

    fun remove(account: String) = prefs.edit().remove(account).apply()
}
