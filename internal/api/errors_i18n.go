package api

// Error sandesh teenon bhasha me (English / हिन्दी / 中文).
//
// Server ke andar error Hinglish me likhe hain (code padhne wale ke
// liye saaf). Bahar jaate samay ye middleware grahak ki bhasha me
// badal deta hai: X-WapiX-Language header pehle, phir
// Accept-Language, na mile to English. Dashboard chuni bhasha
// Accept-Language me bhejta hai; API customer bhi wahi header
// bhejkar apni bhasha pa sakta hai.
//
// Naya error jodo to yahan uska anuvaad bhi jodo — test
// (errors_i18n_test.go) code ke saare writeError sandesh gin kar
// pakad leta hai agar anuvaad bhool gaye.

import (
	"bytes"
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
)

type errorText struct{ en, hi, zh string }

// errorTranslations is keyed by the internal (Hinglish) message.
var errorTranslations = map[string]errorText{
	// Aam / raasta
	"raasta nahi mila":                                             {"No such route", "ऐसा कोई route नहीं है", "未找到该路径"},
	"is raaste par ye method nahi chalta":                          {"This method is not allowed on this route", "इस रास्ते पर यह method नहीं चलता", "此路径不支持该方法"},
	"JSON body sahi nahi hai":                                      {"The JSON body is not valid", "JSON body सही नहीं है", "JSON 请求体不正确"},
	"JSON body sahi nahi hai ya file bahut badi hai":               {"The JSON body is not valid or the file is too large", "JSON body सही नहीं है या फ़ाइल बहुत बड़ी है", "JSON 请求体不正确或文件过大"},
	"bahut zyada koshish ho gayi hai, thodi der baad aayein":       {"Too many attempts, please try again later", "बहुत ज़्यादा कोशिश हो गई है, थोड़ी देर बाद आएँ", "尝试次数过多，请稍后再试"},
	"bahut zyada galat koshish ho gayi hai, 15 minute baad aayein": {"Too many failed attempts, please come back after 15 minutes", "बहुत ज़्यादा गलत कोशिश हो गई है, 15 मिनट बाद आएँ", "失败尝试次数过多，请 15 分钟后再来"},
	"rate limit poori ho gayi hai, thodi der baad koshish karein":  {"Rate limit reached, please try again later", "रेट सीमा पूरी हो गई है, थोड़ी देर बाद कोशिश करें", "已达到速率上限，请稍后再试"},
	"dashboard build nahi hai, API /api/v1 par hai":                {"Dashboard build is not available; the API is at /api/v1", "डैशबोर्ड build नहीं है, API /api/v1 पर है", "控制台构建不可用；API 位于 /api/v1"},

	// Pehchan / auth
	"login zaroori hai": {"Login is required", "लॉगिन ज़रूरी है", "需要登录"},
	"login ya Authorization: Bearer <api-key> zaroori hai": {"Login or Authorization: Bearer <api-key> is required", "लॉगिन या Authorization: Bearer <api-key> ज़रूरी है", "需要登录或 Authorization: Bearer <api-key>"},
	"session khatm ho gaya hai, dobara login karein":       {"Your session has ended, please log in again", "आपका सेशन खत्म हो गया है, दोबारा लॉगिन करें", "会话已结束，请重新登录"},
	"key sahi nahi hai":                       {"Invalid key", "कुंजी सही नहीं है", "密钥不正确"},
	"api key sahi nahi hai":                   {"Invalid API key", "API कुंजी सही नहीं है", "API 密钥不正确"},
	"email ya password sahi nahi hai":         {"Wrong email or password", "ईमेल या पासवर्ड सही नहीं है", "邮箱或密码不正确"},
	"email sahi nahi lag raha":                {"The email does not look valid", "ईमेल सही नहीं लग रहा", "邮箱看起来不正确"},
	"naam zaroori hai":                        {"Name is required", "नाम ज़रूरी है", "姓名必填"},
	"password kam se kam 8 akshar ka rakhein": {"Password must be at least 8 characters", "पासवर्ड कम से कम 8 अक्षर का रखें", "密码至少 8 个字符"},
	"password bahut bada hai — zyada se zyada 72 byte (lagbhag 72 English akshar) rakhein": {"Password is too long — keep it to at most 72 bytes (about 72 English characters)", "पासवर्ड बहुत बड़ा है — ज़्यादा से ज़्यादा 72 byte (लगभग 72 English अक्षर) रखें", "密码太长 — 最多 72 字节（约 72 个英文字符）"},
	"ye email pehle se darj hai — login karke dekhein":                                     {"This email is already registered — try logging in", "यह ईमेल पहले से दर्ज है — लॉगिन करके देखें", "该邮箱已注册 — 请尝试登录"},
	"account nahi ban paya":                                          {"Could not create the account. Nothing was changed. Submit it again.", "खाता नहीं बन पाया", "账户创建失败"},
	"login nahi ho paya":                                             {"Could not complete login. Check the details and try once more.", "लॉगिन नहीं हो पाया", "登录失败"},
	"pehchan ki jaanch nahi ho payi":                                 {"Could not verify identity. Check the details and try once more.", "पहचान की जाँच नहीं हो पाई", "无法验证身份"},
	"default customer set nahi hai":                                  {"Default customer is not set", "डिफ़ॉल्ट ग्राहक सेट नहीं है", "未设置默认客户"},
	"naya password purane se alag rakhein":                           {"The new password must be different from the current one", "नया पासवर्ड पुराने से अलग रखें", "新密码须与当前密码不同"},
	"is account par password set nahi hai — admin se sampark karein": {"No password is set on this account — please contact the admin", "इस खाते पर पासवर्ड सेट नहीं है — admin से संपर्क करें", "此账户未设置密码 — 请联系管理员"},
	"ye admin ka kaam hai — admin key zaroori hai":                   {"This is an admin task — an admin key is required", "यह admin का काम है — admin कुंजी ज़रूरी है", "这是管理员操作 — 需要管理员密钥"},
	"naye account banana abhi band hai":                              {"New account creation is currently closed", "नए खाते बनाना अभी बंद है", "目前已暂停新账户注册"},
	"maintenance chal raha hai — thodi der baad aayein":              {"Maintenance is in progress — please come back shortly", "Maintenance चल रहा है — थोड़ी देर बाद आएँ", "系统维护中 — 请稍后再来"},
	"ye email kisi aur account par hai":                              {"This email is already used by another account", "यह ईमेल किसी और खाते पर है", "该邮箱已被其他账户使用"},
	"naam 1 se 80 akshar ke beech rakhein":                           {"Keep the name between 1 and 80 characters", "नाम 1 से 80 अक्षर के बीच रखें", "姓名须为 1 至 80 个字符"},
	"session suchi nahi mil payi":                                    {"Could not load the session list. Refresh the page to retry. If it still fails, the server may be down.", "सेशन सूची नहीं मिल पाई", "无法加载会话列表"},
	"session nahi mila":                                              {"Session not found", "सेशन नहीं मिला", "未找到会话"},
	"session band nahi ho paya":                                      {"Could not close the session. Nothing was changed. Submit it again.", "सेशन बंद नहीं हो पाया", "无法关闭会话"},
	"settings nahi mil payi":                                         {"Could not load settings. Refresh the page to retry. If it still fails, the server may be down.", "Settings नहीं मिल पाई", "无法加载设置"},
	"badalne ke liye koi setting bhejein":                            {"Send at least one setting to change", "बदलने के लिए कोई setting भेजें", "请至少发送一项要更改的设置"},
	"profile photo nahi hai":                                         {"No profile photo is set", "प्रोफ़ाइल फ़ोटो नहीं लगी है", "尚未设置头像"},
	"profile photo nahi mil payi":                                    {"Could not load the profile photo. Refresh the page to retry. If it still fails, the server may be down.", "प्रोफ़ाइल फ़ोटो नहीं मिल पाई", "无法加载头像"},
	"profile photo nahi lag payi":                                    {"Could not save the profile photo. Nothing was changed. Submit it again.", "प्रोफ़ाइल फ़ोटो नहीं लग पाई", "无法保存头像"},
	"profile photo nahi hat payi":                                    {"Could not remove the profile photo. Nothing was changed. Submit it again.", "प्रोफ़ाइल फ़ोटो नहीं हट पाई", "无法移除头像"},
	"photo file sahi nahi hai ya bahut badi hai":                     {"The photo file is not valid or is too large", "फ़ोटो फ़ाइल सही नहीं है या बहुत बड़ी है", "照片文件不正确或过大"},
	"photo file zaroori hai":                                         {"A photo file is required", "फ़ोटो फ़ाइल ज़रूरी है", "需要照片文件"},
	"photo file padh nahi paye":                                      {"Could not read the photo file", "फ़ोटो फ़ाइल पढ़ नहीं पाए", "无法读取照片文件"},
	"photo file khali hai":                                           {"The photo file is empty", "फ़ोटो फ़ाइल खाली है", "照片文件为空"},
	"photo 8 MB se badi hai":                                         {"The photo is larger than 8 MB", "फ़ोटो 8 MB से बड़ी है", "照片大于 8 MB"},
	"photo JPEG ya PNG honi chahiye":                                 {"The photo must be a JPEG or PNG image", "फ़ोटो JPEG या PNG होनी चाहिए", "照片须为 JPEG 或 PNG 图片"},
	"profile nahi badal paya":                                        {"Could not update the profile. Nothing was changed. Submit it again.", "प्रोफ़ाइल नहीं बदल पाया", "无法更新个人资料"},
	"customer nahi badal paya":                                       {"Could not update the customer. Nothing was changed. Submit it again.", "ग्राहक नहीं बदल पाया", "无法更新客户"},

	// Instance
	"instance nahi mila":           {"Instance not found", "इंस्टेंस नहीं मिला", "未找到实例"},
	"instance nahi mil paya":       {"Could not load the instance. Refresh the page to retry. If it still fails, the server may be down.", "इंस्टेंस नहीं मिल पाया", "无法加载实例"},
	"instance suchi nahi mil payi": {"Could not load the instance list. Refresh the page to retry. If it still fails, the server may be down.", "इंस्टेंस सूची नहीं मिल पाई", "无法加载实例列表"},
	"instance nahi ban paya":       {"Could not create the instance. Nothing was changed. Submit it again.", "इंस्टेंस नहीं बन पाया", "实例创建失败"},
	"instance pehle se link hai — dobara link karna ho to pehle logout karein": {"Instance is already linked — log out first if you want to link again", "इंस्टेंस पहले से लिंक है — दोबारा लिंक करना हो तो पहले लॉगआउट करें", "实例已连接 — 如需重新连接，请先登出"},
	"instance pehle se link hai — dobara link se pehle logout karein":          {"Instance is already linked — log out before linking again", "इंस्टेंस पहले से लिंक है — दोबारा लिंक से पहले लॉगआउट करें", "实例已连接 — 重新连接前请先登出"},
	"instance connected nahi hai — pehle link/connect karein":                  {"Instance is not connected — link/connect it first", "इंस्टेंस connected नहीं है — पहले लिंक/connect करें", "实例未连接 — 请先连接"},
	"phone desh-code ke saath sirf ank me hona chahiye (7–15 ank)":             {"Phone must be digits only with country code (7–15 digits)", "फ़ोन देश-कोड के साथ सिर्फ़ अंकों में होना चाहिए (7–15 अंक)", "电话号码须为带国家代码的纯数字（7–15 位）"},
	"link shuru nahi ho paya": {"Could not start linking. Check the details and try once more.", "लिंक शुरू नहीं हो पाया", "无法开始连接"},
	"pairing code nahi ban paya — number desh-code ke saath sahi hai jaanch lein, ya number khali chhodkar QR code se link karein": {"The pairing code could not be created — check the number with its country code, or leave the number empty and link with a QR code", "Pairing code नहीं बन पाया — देश-कोड के साथ नंबर सही है जाँच लें, या नंबर खाली छोड़कर QR code से लिंक करें", "无法生成配对码 — 请检查带国家代码的号码，或留空号码用二维码连接"},
	"WhatsApp se jud nahi paya — kuch der baad dobara koshish karein, ya number khali chhodkar QR code se link karein":             {"Could not connect to WhatsApp — try again in a little while, or leave the number empty and link with a QR code", "WhatsApp से जुड़ नहीं पाया — कुछ देर बाद दोबारा कोशिश करें, या नंबर खाली छोड़कर QR code से लिंक करें", "无法连接 WhatsApp — 请稍后再试，或留空号码用二维码连接"},
	"is instance par link pehle se chal raha hai — QR/code ka samay khatm hone dein ya logout karke dobara link karein":            {"Linking is already in progress on this instance — let the QR/code expire, or log out and link again", "इस इंस्टेंस पर लिंक पहले से चल रहा है — QR/code का समय खत्म होने दें या लॉगआउट करके दोबारा लिंक करें", "此实例正在连接中 — 请等待二维码/配对码过期，或登出后重新连接"},
	"logout nahi ho paya":                                 {"Could not complete logout. Check the details and try once more.", "लॉगआउट नहीं हो पाया", "登出失败"},
	"instance band nahi ho paya":                          {"Could not close the instance. Nothing was changed. Submit it again.", "इंस्टेंस बंद नहीं हो पाया", "无法关闭实例"},
	"diya gaya pata/number sahi nahi hai":                 {"That address or number is not valid", "दिया गया पता/नंबर सही नहीं है", "所给地址/号码不正确"},
	"instance-scoped key se naya instance nahi ban sakta": {"A new instance cannot be created with an instance-scoped key", "इंस्टेंस-सीमित कुंजी से नया इंस्टेंस नहीं बन सकता", "实例范围密钥不能创建新实例"},

	// Message / media / status
	"to aur text dono zaroori hain":                                                  {"Both 'to' and 'text' are required", "'to' और 'text' दोनों ज़रूरी हैं", "'to' 和 'text' 均为必填"},
	"to me number desh-code ke saath sirf ank me hona chahiye (7–15 ank)":            {"'to' must be a number in digits only with country code (7–15 digits)", "'to' में नंबर देश-कोड के साथ सिर्फ़ अंकों में होना चाहिए (7–15 अंक)", "'to' 须为带国家代码的纯数字号码（7–15 位）"},
	"is instance se message ki raftaar seema poori ho gayi hai":                      {"The message rate limit for this instance is full", "इस इंस्टेंस से संदेश की रफ़्तार सीमा पूरी हो गई है", "此实例的消息速率上限已满"},
	"message queue me nahi ja paya":                                                  {"Could not queue the message. It was not sent. Send it again.", "संदेश कतार में नहीं जा पाया", "消息无法加入队列"},
	"message nahi mila":                                                              {"Message not found", "संदेश नहीं मिला", "未找到消息"},
	"message nahi mil paya":                                                          {"Could not load the message. Refresh the page to retry. If it still fails, the server may be down.", "संदेश नहीं मिल पाया", "无法加载消息"},
	"multipart body sahi nahi hai ya file bahut badi hai":                            {"The multipart body is not valid or the file is too large", "multipart body सही नहीं है या फ़ाइल बहुत बड़ी है", "multipart 请求体不正确或文件过大"},
	"upload file padhna fail":                                                        {"Reading the uploaded file failed", "अपलोड फ़ाइल पढ़ना विफल रहा", "读取上传文件失败"},
	"upload file khali hai":                                                          {"The uploaded file is empty", "अपलोड फ़ाइल खाली है", "上传文件为空"},
	"media 64 MB se bada hai":                                                        {"Media is larger than 64 MB", "मीडिया 64 MB से बड़ा है", "媒体大于 64 MB"},
	"upload rakhna fail":                                                             {"Storing the upload failed", "अपलोड रखना विफल रहा", "保存上传文件失败"},
	"type image/video/document/audio me se ek hona chahiye":                          {"Type must be one of image/video/document/audio", "प्रकार image/video/document/audio में से एक होना चाहिए", "类型须为 image/video/document/audio 之一"},
	"status ka type sirf text, image ya video ho sakta hai":                          {"Status type can only be text, image or video", "स्टेटस का प्रकार सिर्फ़ text, image या video हो सकता है", "状态类型只能是 text、image 或 video"},
	"media url sahi http/https public pata hona chahiye":                             {"Media URL must be a valid public http/https address", "मीडिया URL सही http/https सार्वजनिक पता होना चाहिए", "媒体 URL 须为有效的公开 http/https 地址"},
	"to zaroori hai (number ya group JID)":                                           {"'to' is required (number or group JID)", "'to' ज़रूरी है (नंबर या समूह JID)", "'to' 必填（号码或群组 JID）"},
	"to me number (desh-code ke saath, 7–15 ank) ya group JID (…@g.us) hona chahiye": {"'to' must be a number (with country code, 7–15 digits) or a group JID (…@g.us)", "'to' में नंबर (देश-कोड के साथ, 7–15 अंक) या समूह JID (…@g.us) होना चाहिए", "'to' 须为号码（带国家代码，7–15 位）或群组 JID（…@g.us）"},
	"media ke liye url ya file upload zaroori hai":                                   {"A URL or file upload is required for media", "मीडिया के लिए URL या फ़ाइल अपलोड ज़रूरी है", "媒体需要 URL 或文件上传"},
	"group message ke liye text ya media zaroori hai":                                {"Text or media is required for a group message", "समूह संदेश के लिए text या मीडिया ज़रूरी है", "群组消息需要文本或媒体"},
	"status ke liye text ya media zaroori hai":                                       {"Text or media is required for status", "स्टेटस के लिए text या मीडिया ज़रूरी है", "状态需要文本或媒体"},
	"group_id …@g.us roop me zaroori hai (groups suchi se milega)":                   {"group_id is required in …@g.us form (get it from the groups list)", "group_id …@g.us रूप में ज़रूरी है (समूह सूची से मिलेगा)", "group_id 须为 …@g.us 形式（可从群组列表获取）"},

	// Chat
	"chat suchi nahi mil payi":                        {"Could not load the chat list. Refresh the page to retry. If it still fails, the server may be down.", "चैट सूची नहीं मिल पाई", "无法加载聊天列表"},
	"chat_jid zaroori hai":                            {"chat_jid is required", "chat_jid ज़रूरी है", "chat_jid 必填"},
	"before_id aur after_id ek saath nahi chal sakte": {"before_id and after_id cannot be used together", "before_id और after_id एक साथ नहीं चल सकते", "before_id 和 after_id 不能同时使用"},
	"before_id/after_id is chat ka message nahi hai":  {"before_id/after_id is not a message of this chat", "before_id/after_id इस चैट का संदेश नहीं है", "before_id/after_id 不是此聊天的消息"},
	"chat message nahi mil paye":                      {"Could not load chat messages. Refresh the page to retry. If it still fails, the server may be down.", "चैट संदेश नहीं मिल पाए", "无法加载聊天消息"},
	"chat padha darj nahi ho paya":                    {"The chat could not be marked as read", "चैट पढ़ा दर्ज नहीं हो पाया", "无法将聊天标记为已读"},
	"media nahi mila":                                 {"Media not found", "मीडिया नहीं मिला", "未找到媒体"},
	"media nahi mil paya":                             {"Could not load the media. Refresh the page to retry. If it still fails, the server may be down.", "मीडिया नहीं मिल पाया", "无法加载媒体"},

	// Group / check-number
	"phone query zaroori hai, jaise ?phone=919876543210":                            {"Phone query is required, e.g. ?phone=919876543210", "phone query ज़रूरी है, जैसे ?phone=919876543210", "需要 phone 查询参数，如 ?phone=919876543210"},
	"phones suchi khali hai":                                                        {"The phones list is empty", "phones सूची खाली है", "phones 列表为空"},
	"ek baar me zyada se zyada 100 number jaanch sakte hain":                        {"At most 100 numbers can be checked at a time", "एक बार में ज़्यादा से ज़्यादा 100 नंबर जाँच सकते हैं", "一次最多可检查 100 个号码"},
	"har number desh-code ke saath sirf ank me hona chahiye (7–15 ank)":             {"Every number must be digits only with country code (7–15 digits)", "हर नंबर देश-कोड के साथ सिर्फ़ अंकों में होना चाहिए (7–15 अंक)", "每个号码须为带国家代码的纯数字（7–15 位）"},
	"har participant number desh-code ke saath sirf ank me hona chahiye (7–15 ank)": {"Every participant number must be digits only with country code (7–15 digits)", "हर प्रतिभागी नंबर देश-कोड के साथ सिर्फ़ अंकों में होना चाहिए (7–15 अंक)", "每个参与者号码须为带国家代码的纯数字（7–15 位）"},
	"group ka name zaroori hai":                                                     {"Group name is required", "समूह का नाम ज़रूरी है", "群组名称必填"},
	"group ka name 25 akshar se bada nahi ho sakta":                                 {"Group name cannot be longer than 25 characters", "समूह का नाम 25 अक्षर से बड़ा नहीं हो सकता", "群组名称不能超过 25 个字符"},
	"groupId …@g.us roop me hona chahiye":                                           {"groupId must be in …@g.us form", "groupId …@g.us रूप में होना चाहिए", "groupId 须为 …@g.us 形式"},
	"action add ya remove hona chahiye":                                             {"Action must be add or remove", "action add या remove होना चाहिए", "action 须为 add 或 remove"},
	"participants suchi khali hai":                                                  {"The participants list is empty", "प्रतिभागी सूची खाली है", "参与者列表为空"},
	"invite link reset GET se nahi hota — POST /invite-link/reset use karein":       {"Invite link reset does not work with GET — use POST /invite-link/reset", "आमंत्रण लिंक रीसेट GET से नहीं होता — POST /invite-link/reset उपयोग करें", "邀请链接重置不能用 GET — 请使用 POST /invite-link/reset"},
	"number jaanch nahi ho payi":                                                    {"Could not complete number check. Check the details and try once more.", "नंबर जाँच नहीं हो पाई", "号码检查失败"},
	"group suchi nahi mil payi":                                                     {"Could not load the group list. Refresh the page to retry. If it still fails, the server may be down.", "समूह सूची नहीं मिल पाई", "无法加载群组列表"},
	"group nahi ban paya":                                                           {"Could not create the group. Nothing was changed. Submit it again.", "समूह नहीं बन पाया", "群组创建失败"},
	"group sadasya nahi mil paye":                                                   {"Could not load group members. Refresh the page to retry. If it still fails, the server may be down.", "समूह सदस्य नहीं मिल पाए", "无法加载群组成员"},
	"sadasya nahi badal paye":                                                       {"Could not update members. Nothing was changed. Submit it again.", "सदस्य नहीं बदल पाए", "无法更新成员"},
	"invite link nahi mil paya":                                                     {"Could not load the invite link. Refresh the page to retry. If it still fails, the server may be down.", "आमंत्रण लिंक नहीं मिल पाया", "无法获取邀请链接"},

	// Webhook
	"webhook nahi mil paya":                                {"Could not load the webhook. Refresh the page to retry. If it still fails, the server may be down.", "वेबहुक नहीं मिल पाया", "无法加载 Webhook"},
	"webhook nahi hat paya":                                {"Could not remove the webhook. Nothing was changed. Submit it again.", "वेबहुक नहीं हट पाया", "无法删除 Webhook"},
	"webhook set nahi ho paya":                             {"Could not set the webhook. Nothing was changed. Submit it again.", "वेबहुक सेट नहीं हो पाया", "Webhook 设置失败"},
	"webhook url sahi http/https public pata hona chahiye": {"Webhook URL must be a valid public http/https address", "वेबहुक URL सही http/https सार्वजनिक पता होना चाहिए", "Webhook URL 须为有效的公开 http/https 地址"},
	"webhook set nahi hai — pehle PUT /webhook se URL set karein, phir test karein": {"Webhook is not set — first set the URL with PUT /webhook, then test", "वेबहुक सेट नहीं है — पहले PUT /webhook से URL सेट करें, फिर परीक्षण करें", "Webhook 未设置 — 请先用 PUT /webhook 设置 URL，再测试"},

	// API key
	"api key nahi mili":                              {"API key not found", "API कुंजी नहीं मिली", "未找到 API 密钥"},
	"api key nahi ban payi":                          {"Could not create the API key. Nothing was changed. Submit it again.", "API कुंजी नहीं बन पाई", "API 密钥创建失败"},
	"api key suchi nahi mil payi":                    {"Could not load the API key list. Refresh the page to retry. If it still fails, the server may be down.", "API कुंजी सूची नहीं मिल पाई", "无法加载 API 密钥列表"},
	"api key band nahi ho payi":                      {"Could not revoke the API key. Try once more. If it keeps failing, contact support.", "API कुंजी बंद नहीं हो पाई", "无法吊销 API 密钥"},
	"instance-scoped key se nayi key nahi ban sakti": {"A new key cannot be created with an instance-scoped key", "इंस्टेंस-सीमित कुंजी से नई कुंजी नहीं बन सकती", "实例范围密钥不能创建新密钥"},
	"instance-scoped key se key band nahi ho sakti":  {"A key cannot be revoked with an instance-scoped key", "इंस्टेंस-सीमित कुंजी से कुंजी बंद नहीं हो सकती", "实例范围密钥不能吊销密钥"},

	// Billing / plan / admin
	"customer nahi mila":                                                            {"Customer not found", "ग्राहक नहीं मिला", "未找到客户"},
	"customer ka naam zaroori hai":                                                  {"Customer name is required", "ग्राहक का नाम ज़रूरी है", "客户名称必填"},
	"customer nahi ban paya":                                                        {"Could not create the customer. Nothing was changed. Submit it again.", "ग्राहक नहीं बन पाया", "客户创建失败"},
	"customer ban gaya par API key nahi bani":                                       {"Customer was created but the API key was not", "ग्राहक बन गया पर API कुंजी नहीं बनी", "客户已创建，但 API 密钥未创建"},
	"customer suchi nahi mil payi":                                                  {"Could not load the customer list. Refresh the page to retry. If it still fails, the server may be down.", "ग्राहक सूची नहीं मिल पाई", "无法加载客户列表"},
	"plan starter, growth ya business me se ek hona chahiye":                        {"Plan must be one of starter, growth or business", "प्लान starter, growth या business में से एक होना चाहिए", "套餐须为 starter、growth 或 business 之一"},
	"plan ki jaankari nahi mil payi":                                                {"Could not load plan information. Refresh the page to retry. If it still fails, the server may be down.", "प्लान की जानकारी नहीं मिल पाई", "无法加载套餐信息"},
	"plan nahi badal paya":                                                          {"Could not change the plan. Nothing was changed. Submit it again.", "प्लान नहीं बदल पाया", "无法更改套餐"},
	"server health nahi mil payi":                                                   {"Could not load server health. Refresh the page to retry. If it still fails, the server may be down.", "सर्वर स्वास्थ्य नहीं मिल पाया", "无法加载服务器健康状态"},
	"subscription_ends_at sahi taarikh (RFC3339) honi chahiye":                      {"subscription_ends_at must be a valid date (RFC3339)", "subscription_ends_at सही तारीख़ (RFC3339) होनी चाहिए", "subscription_ends_at 须为有效日期（RFC3339）"},
	"grace_ends_at sahi taarikh (RFC3339) honi chahiye":                             {"grace_ends_at must be a valid date (RFC3339)", "grace_ends_at सही तारीख़ (RFC3339) होनी चाहिए", "grace_ends_at 须为有效日期（RFC3339）"},
	"grace_ends_at subscription khatm hone ke baad aur 7 din ke andar honi chahiye": {"grace_ends_at must be after the subscription ends and within 7 days", "grace_ends_at सदस्यता खत्म होने के बाद और 7 दिन के अंदर होनी चाहिए", "grace_ends_at 须在订阅结束之后且 7 天之内"},
	"subscription_status active, suspended ya cancelled hona chahiye (grace taarikh se banti hai)": {"subscription_status must be active, suspended or cancelled (grace comes from the date)", "subscription_status active, suspended या cancelled होना चाहिए (grace तारीख़ से बनती है)", "subscription_status 须为 active、suspended 或 cancelled（宽限期由日期决定）"},
	"subscription ki jaanch nahi ho payi":                                                                                          {"Could not check subscription. Try once more. If it keeps failing, contact support.", "सदस्यता की जाँच नहीं हो पाई", "无法检查订阅"},
	"subscription ki taarikh nahi lag payi":                                                                                        {"Could not set the subscription date. Nothing was changed. Submit it again.", "सदस्यता की तारीख़ नहीं लग पाई", "无法设置订阅日期"},
	"plan ki instance seema poori ho gayi hai":                                                                                     {"Your plan's instance limit is full", "आपके प्लान की इंस्टेंस सीमा पूरी हो गई है", "您的套餐实例上限已满"},
	"plan ki instance seema 0 hai — naya instance band hai":                                                                        {"Your plan's instance limit is 0 — new instances are disabled", "आपके प्लान की इंस्टेंस सीमा 0 है — नया इंस्टेंस बंद है", "您的套餐实例上限为 0 — 已禁用新实例"},
	"subscription ki sthiti ki wajah se ye kaam ruka hai":                                                                          {"This is blocked because of your subscription status", "सदस्यता की स्थिति की वजह से यह काम रुका है", "由于订阅状态，此操作已被阻止"},
	"subscription band hai (suspended) — naya instance nahi ban sakta, pehle subscription chaalu karein":                           {"Subscription is suspended — a new instance cannot be created; please reactivate the subscription first", "सदस्यता बंद है (suspended) — नया इंस्टेंस नहीं बन सकता, पहले सदस्यता चालू करें", "订阅已暂停 — 无法创建新实例，请先恢复订阅"},
	"subscription radd hai (cancelled) — naya instance nahi ban sakta":                                                             {"Subscription is cancelled — a new instance cannot be created", "सदस्यता रद्द है (cancelled) — नया इंस्टेंस नहीं बन सकता", "订阅已取消 — 无法创建新实例"},
	"subscription ki mohlat (grace) chal rahi hai — maujooda instance chalenge, naya instance subscription badhane ke baad banega": {"Subscription is in its grace period — existing instances keep running; a new instance can be created after renewing", "सदस्यता की मोहलत (grace) चल रही है — मौजूदा इंस्टेंस चलेंगे, नया इंस्टेंस सदस्यता बढ़ाने के बाद बनेगा", "订阅处于宽限期 — 现有实例继续运行，续订后可创建新实例"},
	"subscription band hai (suspended) — message nahi bheja ja sakta":                                                              {"Subscription is suspended — messages cannot be sent", "सदस्यता बंद है (suspended) — संदेश नहीं भेजा जा सकता", "订阅已暂停 — 无法发送消息"},
	"subscription radd hai (cancelled) — message nahi bheja ja sakta":                                                              {"Subscription is cancelled — messages cannot be sent", "सदस्यता रद्द है (cancelled) — संदेश नहीं भेजा जा सकता", "订阅已取消 — 无法发送消息"},

	// Admin controls
	"ye sirf dekhne wala session hai — badlav nahi ho sakta": {"This is a view-only session — changes are not allowed", "यह सिर्फ़ देखने वाला सेशन है — बदलाव नहीं हो सकता", "这是只读会话 — 不允许更改"},
	"default customer delete nahi ho sakta":                  {"The default customer cannot be deleted", "डिफ़ॉल्ट ग्राहक delete नहीं हो सकता", "默认客户不能删除"},
	"customer delete nahi ho paya":                           {"Could not delete the customer. Nothing was changed. Submit it again.", "ग्राहक delete नहीं हो पाया", "无法删除客户"},
	"customer nahi mil paya":                                 {"Could not load the customer. Refresh the page to retry. If it still fails, the server may be down.", "ग्राहक नहीं मिल पाया", "无法加载客户"},
	"password nahi badal paya":                               {"Could not change the password. Nothing was changed. Submit it again.", "पासवर्ड नहीं बदल पाया", "无法更改密码"},
	"customer ka view nahi khul paya":                        {"Could not open the customer view. Try once more. If it keeps failing, contact support.", "ग्राहक का view नहीं खुल पाया", "无法打开客户视图"},
	"rate limit 0 ya usse bada ank hona chahiye":             {"Rate limit must be 0 or a larger number", "रेट सीमा 0 या उससे बड़ा अंक होना चाहिए", "速率上限须为 0 或更大的数字"},
	"rate limit nahi badal payi":                             {"Could not change the rate limit. Nothing was changed. Submit it again.", "रेट सीमा नहीं बदल पाई", "无法更改速率上限"},
	"instance seema 0 ya usse bada ank hona chahiye":         {"Instance limit must be 0 or a larger number", "इंस्टेंस सीमा 0 या उससे बड़ा अंक होना चाहिए", "实例上限须为 0 或更大的数字"},
	"instance seema nahi badal payi":                         {"Could not change the instance limit. Nothing was changed. Submit it again.", "इंस्टेंस सीमा नहीं बदल पाई", "无法更改实例上限"},
	"instance ki sthiti filter sahi nahi hai":                {"The instance state filter is not valid", "इंस्टेंस स्थिति filter सही नहीं है", "实例状态筛选不正确"},
	"instance ka kaam nahi ho paya":                          {"Could not complete the instance action. Check the details and try once more.", "इंस्टेंस का काम नहीं हो पाया", "实例操作失败"},
	"disconnect nahi ho paya":                                {"Could not complete disconnect. Check the details and try once more.", "disconnect नहीं हो पाया", "断开连接失败"},
	"restart nahi ho paya":                                   {"Could not complete restart. Check the details and try once more.", "restart नहीं हो पाया", "重启失败"},
	"limit/offset sahi ank hone chahiye":                     {"limit/offset must be valid numbers", "limit/offset सही अंक होने चाहिए", "limit/offset 须为有效数字"},
	"message suchi nahi mil payi":                            {"Could not load the message list. Refresh the page to retry. If it still fails, the server may be down.", "संदेश सूची नहीं मिल पाई", "无法加载消息列表"},
	"queue ki sthiti nahi mil payi":                          {"Could not load queue status. Refresh the page to retry. If it still fails, the server may be down.", "कतार की स्थिति नहीं मिल पाई", "无法加载队列状态"},
	"queue nahi badal payi":                                  {"Could not change the queue. Nothing was changed. Submit it again.", "कतार नहीं बदल पाई", "无法更改队列"},
	"paused true ya false hona chahiye":                      {"paused must be true or false", "paused true या false होना चाहिए", "paused 须为 true 或 false"},
	"webhook delivery suchi nahi mil payi":                   {"Could not load the webhook delivery list. Refresh the page to retry. If it still fails, the server may be down.", "वेबहुक delivery सूची नहीं मिल पाई", "无法加载 Webhook 投递列表"},
	"announcement nahi mil paya":                             {"Could not load the announcement. Refresh the page to retry. If it still fails, the server may be down.", "घोषणा नहीं मिल पाई", "无法加载公告"},
	"announcement set nahi ho paya":                          {"Could not set the announcement. Nothing was changed. Submit it again.", "घोषणा सेट नहीं हो पाई", "公告设置失败"},
	"announcement hat nahi paya":                             {"Could not remove the announcement. Nothing was changed. Submit it again.", "घोषणा हट नहीं पाई", "无法删除公告"},
	"announcement ka title aur body zaroori hain":            {"Announcement title and body are required", "घोषणा का title और body ज़रूरी हैं", "公告标题和正文必填"},
	"announcement bahut bada hai":                            {"The announcement is too long", "घोषणा बहुत बड़ी है", "公告过长"},
	"settings set nahi ho payi":                              {"Could not save settings. Nothing was changed. Submit it again.", "सेटिंग सेट नहीं हो पाई", "设置保存失败"},
	"send_interval_ms 0 se 60000 ke beech hona chahiye":      {"send_interval_ms must be between 0 and 60000", "send_interval_ms 0 से 60000 के बीच होना चाहिए", "send_interval_ms 须在 0 到 60000 之间"},
	"plan keemat nahi mil payi":                              {"Could not load plan prices. Refresh the page to retry. If it still fails, the server may be down.", "प्लान कीमत नहीं मिल पाई", "无法加载套餐价格"},
	"plan keemat set nahi ho payi":                           {"Could not save plan prices. Nothing was changed. Submit it again.", "प्लान कीमत सेट नहीं हो पाई", "套餐价格保存失败"},
	"keemat 0 ya usse badi honi chahiye aur currency 3 akshar ka code hona chahiye": {"Amount must be 0 or more and currency must be a 3-letter code", "कीमत 0 या उससे बड़ी होनी चाहिए और currency 3 अक्षर का code होना चाहिए", "金额须为 0 或更大，货币须为 3 字母代码"},
	"audit log nahi mil paya": {"Could not load the audit log. Refresh the page to retry. If it still fails, the server may be down.", "audit log नहीं मिल पाया", "无法加载审计日志"},
	"status filter active, grace, suspended ya cancelled me se ek hona chahiye":         {"The status filter must be one of active, grace, suspended or cancelled", "status filter active, grace, suspended या cancelled में से एक होना चाहिए", "status 筛选须为 active、grace、suspended 或 cancelled 之一"},
	"expiry filter expiring_7, expiring_30, expired ya no_expiry me se ek hona chahiye": {"The expiry filter must be one of expiring_7, expiring_30, expired or no_expiry", "expiry filter expiring_7, expiring_30, expired या no_expiry में से एक होना चाहिए", "expiry 筛选须为 expiring_7、expiring_30、expired 或 no_expiry 之一"},
	"backup nahi ban paya": {"Could not create the backup. Nothing was changed. Submit it again.", "backup नहीं बन पाया", "备份创建失败"},
	"instance link nahi hai — restart ke liye pehle link karein": {"Instance is not linked — link it first before restarting", "इंस्टेंस लिंक नहीं है — restart के लिए पहले लिंक करें", "实例未连接 — 重启前请先连接"},

	// Customer drishya (message suchi / usage / naam)
	"status queued, sending, sent, failed ya cancelled hona chahiye":                   {"Status must be queued, sending, sent, failed or cancelled", "status queued, sending, sent, failed या cancelled होना चाहिए", "状态须为 queued、sending、sent、failed 或 cancelled"},
	"message ab kataar me nahi hai — sirf kataar wala message cancel ho sakta hai":     {"The message is no longer queued — only a queued message can be cancelled", "संदेश अब कतार में नहीं है — सिर्फ़ कतार वाला संदेश रद्द हो सकता है", "该消息已不在队列中 — 只有排队中的消息可以取消"},
	"sirf failed ya cancelled message dobara kataar me ja sakta hai":                   {"Only a failed or cancelled message can be queued again", "सिर्फ़ failed या cancelled संदेश दोबारा कतार में जा सकता है", "只有失败或已取消的消息可以重新排队"},
	"message cancel nahi ho paya":                                                      {"Could not cancel the message. Try once more. If it keeps failing, contact support.", "संदेश रद्द नहीं हो पाया", "无法取消该消息"},
	"message dobara kataar me nahi ja paya":                                            {"The message could not be queued again", "संदेश दोबारा कतार में नहीं जा पाया", "无法将该消息重新排队"},
	"Idempotency-Key 1–128 akshar ka hona chahiye, sirf printable ASCII bina space ke": {"Idempotency-Key must be 1–128 characters, printable ASCII only, without spaces", "Idempotency-Key 1–128 अक्षर का होना चाहिए, सिर्फ़ printable ASCII बिना space के", "Idempotency-Key 须为 1–128 个字符，仅限可打印 ASCII 且不能有空格"},
	"webhook delivery nahi mili":                                                       {"Webhook delivery not found", "Webhook delivery नहीं मिली", "未找到该 Webhook 投递记录"},
	"webhook delivery nahi mil payi":                                                   {"Could not load the webhook delivery. Refresh the page to retry. If it still fails, the server may be down.", "Webhook delivery नहीं मिल पाई", "无法加载该 Webhook 投递记录"},
	"sirf failed ya dropped delivery replay ho sakti hai":                              {"Only a failed or dropped delivery can be replayed", "सिर्फ़ failed या dropped delivery replay हो सकती है", "只有失败或已丢弃的投递可以重放"},
	"is delivery ka payload rakha nahi hai — replay nahi ho sakta":                     {"This delivery has no stored payload — it cannot be replayed", "इस delivery का payload रखा नहीं है — replay नहीं हो सकता", "此投递没有保存的 payload — 无法重放"},
	"webhook set nahi hai — pehle PUT /webhook se URL set karein, phir replay karein":  {"No webhook is set — set the URL with PUT /webhook first, then replay", "Webhook set नहीं है — पहले PUT /webhook से URL set करें, फिर replay करें", "尚未设置 Webhook — 请先用 PUT /webhook 设置 URL，再重放"},
	"webhook bhejna abhi band hai — thodi der baad koshish karein":                     {"Webhook sending is currently unavailable — please try again shortly", "Webhook भेजना अभी बंद है — थोड़ी देर बाद कोशिश करें", "Webhook 发送暂时不可用 — 请稍后再试"},
	"status pending, delivered, failed ya dropped hona chahiye":                        {"Status must be pending, delivered, failed or dropped", "status pending, delivered, failed या dropped होना चाहिए", "状态须为 pending、delivered、failed 或 dropped"},
	"usage ankde nahi mil paye":                                                        {"Could not load usage figures. Refresh the page to retry. If it still fails, the server may be down.", "usage अंकड़े नहीं मिल पाए", "无法加载用量数据"},
	"instance ka naam 1 se 80 akshar ka hona chahiye, bina control akshar ke":          {"Instance name must be 1 to 80 characters, without control characters", "इंस्टेंस का नाम 1 से 80 अक्षर का होना चाहिए, बिना control अक्षर के", "实例名称须为 1 到 80 个字符，且不含控制字符"},
	"instance ka naam nahi badal paya":                                                 {"Could not change the instance name. Nothing was changed. Submit it again.", "इंस्टेंस का नाम नहीं बदल पाया", "无法更改实例名称"},

	// Checkpoint
	"checkpoint data base64 me sahi nahi hai":                                                         {"Checkpoint data is not valid base64", "चेकपॉइंट डेटा base64 में सही नहीं है", "检查点数据不是有效的 base64"},
	"checkpoint ka kaam nahi ho paya":                                                                 {"Could not complete the checkpoint operation. Check the details and try once more.", "चेकपॉइंट का काम नहीं हो पाया", "检查点操作失败"},
	"import ho gaya, par instance ki sthiti nahi mil payi":                                            {"Import succeeded, but the instance status could not be loaded", "आयात हो गया, पर इंस्टेंस की स्थिति नहीं मिल पाई", "导入成功，但无法加载实例状态"},
	"instance-scoped key se checkpoint nahi ho sakta — ye malik ka kaam hai, customer key use karein": {"Checkpoint is not allowed with an instance-scoped key — this is the owner's task, use the customer key", "इंस्टेंस-सीमित कुंजी से चेकपॉइंट नहीं हो सकता — यह मालिक का काम है, ग्राहक कुंजी उपयोग करें", "实例范围密钥不能使用检查点 — 这是所有者的操作，请使用客户密钥"},
	"passphrase kam se kam 12 akshar ka hona chahiye":                                                 {"Passphrase must be at least 12 characters", "पासफ़्रेज़ कम से कम 12 अक्षर का होना चाहिए", "口令至少 12 个字符"},
	"link nahi hai — checkpoint ke liye pehle WhatsApp link karein":                                   {"Not linked — link WhatsApp first for a checkpoint", "लिंक नहीं है — चेकपॉइंट के लिए पहले WhatsApp लिंक करें", "未连接 — 请先连接 WhatsApp 再使用检查点"},
	"session DB me nahi mila — pehchan pehle hi saaf ho chuki lagti hai, dobara link karein":          {"Saved session not found. It looks already cleared, so link the number again.", "सेशन DB में नहीं मिला — पहचान पहले ही साफ़ हो चुकी लगती है, दोबारा लिंक करें", "数据库中未找到会话 — 身份似乎已被清除，请重新连接"},
	"checkpoint file sahi nahi hai":                                                                   {"The checkpoint file is not valid", "चेकपॉइंट फ़ाइल सही नहीं है", "检查点文件不正确"},
	"passphrase galat hai ya checkpoint file kharab hai":                                              {"Passphrase is wrong or the checkpoint file is damaged", "पासफ़्रेज़ गलत है या चेकपॉइंट फ़ाइल खराब है", "口令错误或检查点文件已损坏"},
	"instance connected/link-pending hai — checkpoint import se pehle use disconnect karein":          {"Instance is connected/link-pending — disconnect it before checkpoint import", "इंस्टेंस connected/link-pending है — चेकपॉइंट आयात से पहले उसे disconnect करें", "实例已连接/等待连接 — 导入检查点前请先断开"},
	"ye session pehle se kisi doosre instance par bandha hai":                                         {"This session is already bound to another instance", "यह सेशन पहले से किसी दूसरे इंस्टेंस पर बँधा है", "此会话已绑定到另一个实例"},
	"data khali hai": {"Data is empty", "डेटा खाली है", "数据为空"},

	// Instance detail / disconnect karan
	"band kiya gaya hai":       {"Closed manually", "बंद किया गया है", "已手动关闭"},
	"connection kata":          {"Connection dropped", "कनेक्शन कटा", "连接已断开"},
	"device hataya gaya (401)": {"Device was removed (401)", "डिवाइस हटाया गया (401)", "设备已被移除 (401)"},
	"link hua lekin session taiyaar nahi ho paya (readiness probe fail)":                                  {"Linked, but the session is not ready yet. Wait a minute and check again.", "लिंक हो गया, पर सेशन अभी तैयार नहीं है। एक मिनट रुककर फिर देखें।", "已连接，但会话尚未就绪。请等一分钟再查看。"},
	"zombie session: connected dikh raha tha par jawab nahi de raha, dobara jodne ki koshish ho rahi hai": {"The session looked connected but stopped responding. Reconnecting.", "सेशन जुड़ा दिख रहा था पर जवाब नहीं दे रहा था। दोबारा जोड़ रहे हैं।", "会话看起来已连接但已无响应，正在重新连接。"},
	"link ka samay khatm ho gaya, dobara link karein":                                                     {"Link time ran out, please link again", "लिंक का समय खत्म हो गया, दोबारा लिंक करें", "连接已超时，请重新连接"},
	"link ka intezaar hai": {"Waiting for linking", "लिंक का इंतज़ार है", "等待连接"},
	"checkpoint import ho gaya hai — connect ka intezaar hai":                                      {"Checkpoint imported, waiting to connect", "चेकपॉइंट आयात हो गया है, connect का इंतज़ार है", "检查点已导入，等待连接"},
	"link ho gaya hai, connect ka intezaar hai":                                                    {"Linked, waiting to connect", "लिंक हो गया है, connect का इंतज़ार है", "已连接，等待连接完成"},
	"logout ho gaya hai, dobara link karein":                                                       {"Logged out, please link again", "लॉगआउट हो गया है, दोबारा लिंक करें", "已退出登录，请重新连接"},
	"restart ke baad connect nahi ho paya":                                                         {"Could not connect after restart", "रीस्टार्ट के बाद connect नहीं हो पाया", "重启后无法连接"},
	"instance par link pehle se chal raha hai — QR/code ka samay khatm hone dein ya logout karein": {"Linking is already in progress on this instance — let the QR/code expire or log out", "इंस्टेंस पर लिंक पहले से चल रहा है — QR/कोड का समय खत्म होने दें या लॉगआउट करें", "此实例正在连接中 — 请等待二维码/配对码过期或先登出"},
	"client outdated: whatsmeow update chahiye":                                                    {"WhatsApp no longer accepts this client version. The server needs an update.", "WhatsApp अब इस client version को नहीं मान रहा। सर्वर अपडेट चाहिए।", "WhatsApp 不再接受此客户端版本，服务器需要更新。"},

	// Message fail karan (queue)
	"session: media ka URL ya upload file dono nahi hain":  {"Media has neither a URL nor an uploaded file", "मीडिया का URL या अपलोड फ़ाइल दोनों नहीं हैं", "媒体既没有 URL 也没有上传文件"},
	"session: media URL par redirect bahut zyada hain":     {"Too many redirects on the media URL", "मीडिया URL पर redirect बहुत ज़्यादा हैं", "媒体 URL 重定向过多"},
	"session: media URL me host nahi hai":                  {"Media URL has no host", "मीडिया URL में host नहीं है", "媒体 URL 没有主机"},
	"session: media URL private pate par hai, mana hai":    {"Media URL points to a private address; not allowed", "मीडिया URL निजी पते पर है, मना है", "媒体 URL 指向私有地址，不允许"},
	"session: media URL sahi http/https pata hona chahiye": {"Media URL must be a valid http/https address", "मीडिया URL सही http/https पता होना चाहिए", "媒体 URL 须为有效的 http/https 地址"},
	"session: media URL sirf http/https ho sakta hai":      {"Media URL can only be http/https", "मीडिया URL सिर्फ़ http/https हो सकता है", "媒体 URL 只能是 http/https"},
	"session: media URL se khali file aayi":                {"The media URL returned an empty file", "मीडिया URL से खाली फ़ाइल आई", "媒体 URL 返回了空文件"},

	// Batch (bulk) + opt-out
	"batch nahi mila":                                              {"Batch not found", "बैच नहीं मिला", "未找到批次"},
	"batch nahi mil paya":                                          {"Could not load the batch. Refresh the page to retry. If it still fails, the server may be down.", "बैच नहीं मिल पाया", "无法加载批次"},
	"batch suchi nahi mil payi":                                    {"Could not load the batch list. Refresh the page to retry. If it still fails, the server may be down.", "बैच सूची नहीं मिल पाई", "无法加载批次列表"},
	"batch nahi ban paya":                                          {"Could not create the batch. Nothing was changed. Submit it again.", "बैच नहीं बन पाया", "批次创建失败"},
	"batch ka naam 120 akshar se bada nahi ho sakta":               {"Batch name cannot be longer than 120 characters", "बैच का नाम 120 अक्षर से बड़ा नहीं हो सकता", "批次名称不能超过 120 个字符"},
	"recipients suchi khali hai":                                   {"The recipients list is empty", "recipients सूची खाली है", "收件人列表为空"},
	"ek batch me zyada se zyada 10000 recipient ho sakte hain":     {"A batch can have at most 10000 recipients", "एक बैच में ज़्यादा से ज़्यादा 10000 recipient हो सकते हैं", "一个批次最多可有 10000 个收件人"},
	"messages suchi khali hai":                                     {"The messages list is empty", "messages सूची खाली है", "消息列表为空"},
	"ek batch me zyada se zyada 50 message template ho sakte hain": {"A batch can have at most 50 message templates", "एक बैच में ज़्यादा से ज़्यादा 50 message template हो सकते हैं", "一个批次最多可有 50 个消息模板"},
	"har message template khali nahi hona chahiye":                 {"Every message template must not be empty", "हर message template खाली नहीं होना चाहिए", "每个消息模板都不能为空"},
	"settings sahi nahi hain — typing 0–60, delay 0–3600 (min max se bada nahi), batch_size 0–10000, rest 0–86400 second rakhein": {"Settings are not valid — keep typing 0–60, delay 0–3600 (min not above max), batch_size 0–10000, rest 0–86400 seconds", "Settings सही नहीं हैं — typing 0–60, delay 0–3600 (min max से बड़ा नहीं), batch_size 0–10000, rest 0–86400 second रखें", "设置不正确 — typing 0–60、delay 0–3600（min 不大于 max）、batch_size 0–10000、rest 0–86400 秒"},
	"batch is sthiti me pause nahi ho sakta":                           {"The batch cannot be paused in this state", "बैच इस स्थिति में pause नहीं हो सकता", "批次在当前状态下无法暂停"},
	"batch is sthiti me resume nahi ho sakta":                          {"The batch cannot be resumed in this state", "बैच इस स्थिति में resume नहीं हो सकता", "批次在当前状态下无法继续"},
	"batch is sthiti me cancel nahi ho sakta":                          {"The batch cannot be cancelled in this state", "बैच इस स्थिति में cancel नहीं हो सकता", "批次在当前状态下无法取消"},
	"batch ki sthiti nahi badal payi":                                  {"Could not change the batch state. Nothing was changed. Submit it again.", "बैच की स्थिति नहीं बदल पाई", "无法更改批次状态"},
	"count 0 se 100000 ke beech hona chahiye":                          {"Count must be between 0 and 100000", "Count 0 से 100000 के बीच होना चाहिए", "数量须在 0 到 100000 之间"},
	"phone aur message dono zaroori hain":                              {"Both 'phone' and 'message' are required", "'phone' और 'message' दोनों ज़रूरी हैं", "'phone' 和 'message' 均为必填"},
	"ye number opt-out suchi me hai — use message nahi bheja ja sakta": {"This number is on the opt-out list — messages cannot be sent to it", "यह नंबर opt-out सूची में है — उसे संदेश नहीं भेजा जा सकता", "此号码在退订列表中 — 不能向其发送消息"},
	"opt-out suchi nahi mil payi":                                      {"Could not load the opt-out list. Refresh the page to retry. If it still fails, the server may be down.", "opt-out सूची नहीं मिल पाई", "无法加载退订列表"},
	"opt-out nahi jud paya":                                            {"Could not add the opt-out. Nothing was changed. Submit it again.", "opt-out नहीं जुड़ पाया", "无法添加退订"},
	"opt-out nahi hat paya":                                            {"Could not remove the opt-out. Nothing was changed. Submit it again.", "opt-out नहीं हट पाया", "无法移除退订"},

	// Batch delivery settings
	"preset safe, normal ya fast hona chahiye":                                                {"Preset must be safe, normal or fast", "Preset safe, normal या fast होना चाहिए", "预设须为 safe、normal 或 fast"},
	"scheduled_at sahi samay (RFC3339) hona chahiye":                                          {"scheduled_at must be a valid time (RFC3339)", "scheduled_at सही समय (RFC3339) होना चाहिए", "scheduled_at 须为有效时间（RFC3339）"},
	"quiet_hours ke ghante 0 se 23 ke beech hone chahiye":                                     {"Quiet hours must be between 0 and 23", "Quiet hours के घंटे 0 से 23 के बीच होने चाहिए", "免打扰时段的小时须在 0 到 23 之间"},
	"quiet_hours ka start_hour aur end_hour alag hone chahiye":                                {"Quiet hours start_hour and end_hour must be different", "Quiet hours का start_hour और end_hour अलग होने चाहिए", "免打扰时段的 start_hour 与 end_hour 须不同"},
	"quiet_hours ka timezone sahi nahi hai":                                                   {"The quiet hours timezone is not valid", "Quiet hours का timezone सही नहीं है", "免打扰时段的时区不正确"},
	"hourly_limit aur daily_limit 0 se 100000 ke beech hone chahiye":                          {"hourly_limit and daily_limit must be between 0 and 100000", "hourly_limit और daily_limit 0 से 100000 के बीच होने चाहिए", "hourly_limit 与 daily_limit 须在 0 到 100000 之间"},
	"ek batch me zyada se zyada 50 instance ho sakte hain":                                    {"A batch can have at most 50 instances", "एक बैच में ज़्यादा से ज़्यादा 50 instance हो सकते हैं", "一个批次最多可有 50 个实例"},
	"media type image, video ya document hona chahiye":                                        {"Media type must be image, video or document", "Media type image, video या document होना चाहिए", "媒体类型须为 image、video 或 document"},
	"media_urls me zyada se zyada 50 url ho sakte hain":                                       {"media_urls can have at most 50 URLs", "media_urls में ज़्यादा से ज़्यादा 50 url हो सकते हैं", "media_urls 最多可有 50 个 URL"},
	"links me zyada se zyada 50 link ho sakte hain":                                           {"links can have at most 50 links", "links में ज़्यादा से ज़्यादा 50 link हो सकते हैं", "links 最多可有 50 个链接"},
	"links me har link sahi http/https public pata hona chahiye":                              {"Every link in links must be a valid public http/https address", "links में हर link सही http/https सार्वजनिक पता होना चाहिए", "links 中的每个链接须为有效的公开 http/https 地址"},
	"sequence me zyada se zyada 20 kadam ho sakte hain":                                       {"A sequence can have at most 20 steps", "Sequence में ज़्यादा से ज़्यादा 20 कदम हो सकते हैं", "序列最多可有 20 步"},
	"sequence ke gap_seconds 0 se 3600 ke beech hone chahiye":                                 {"Sequence gap_seconds must be between 0 and 3600", "Sequence के gap_seconds 0 से 3600 के बीच होने चाहिए", "序列 gap_seconds 须在 0 到 3600 之间"},
	"sequence ke text kadam me text zaroori hai":                                              {"A sequence text step requires text", "Sequence के text कदम में text ज़रूरी है", "序列文本步骤需要文本"},
	"sequence kadam ka type text ya media hona chahiye":                                       {"Sequence step type must be text or media", "Sequence कदम का type text या media होना चाहिए", "序列步骤类型须为 text 或 media"},
	"auto_delete_seconds 0 se 604800 ke beech hona chahiye":                                   {"auto_delete_seconds must be between 0 and 604800", "auto_delete_seconds 0 से 604800 के बीच होना चाहिए", "auto_delete_seconds 须在 0 到 604800 之间"},
	"retry_count 0 se 10 aur retry_delay_seconds 0 se 86400 ke beech hone chahiye":            {"retry_count must be between 0 and 10 and retry_delay_seconds between 0 and 86400", "retry_count 0 से 10 और retry_delay_seconds 0 से 86400 के बीच होने चाहिए", "retry_count 须在 0 到 10 之间，retry_delay_seconds 须在 0 到 86400 之间"},
	"auto_stop_fail_percent 0 se 100 aur auto_stop_min_sent 0 se 10000 ke beech hone chahiye": {"auto_stop_fail_percent must be between 0 and 100 and auto_stop_min_sent between 0 and 10000", "auto_stop_fail_percent 0 से 100 और auto_stop_min_sent 0 से 10000 के बीच होने चाहिए", "auto_stop_fail_percent 须在 0 到 100 之间，auto_stop_min_sent 须在 0 到 10000 之间"},

	// Batch message settings
	"kind text, poll, voice, location, contact, sticker ya status hona chahiye":                {"kind must be text, poll, voice, location, contact, sticker or status", "kind text, poll, voice, location, contact, sticker या status होना चाहिए", "kind 须为 text、poll、voice、location、contact、sticker 或 status"},
	"sequence ke saath kind text hi ho sakta hai":                                              {"With a sequence, kind can only be text", "Sequence के साथ kind सिर्फ़ text हो सकता है", "使用 sequence 时 kind 只能为 text"},
	"poll ka sawal zaroori hai":                                                                {"A poll question is required", "Poll का सवाल ज़रूरी है", "投票问题必填"},
	"poll me 2 se 12 option hone chahiye":                                                      {"A poll must have 2 to 12 options", "Poll में 2 से 12 option होने चाहिए", "投票须有 2 到 12 个选项"},
	"poll ke option khali ya dohre nahi hone chahiye":                                          {"Poll options must not be empty or repeated", "Poll के option खाली या दोहरे नहीं होने चाहिए", "投票选项不能为空或重复"},
	"voice_url sahi http/https public pata hona chahiye":                                       {"voice_url must be a valid public http/https address", "voice_url सही http/https सार्वजनिक पता होना चाहिए", "voice_url 须为有效的公开 http/https 地址"},
	"location ke lat -90 se 90 aur lng -180 se 180 ke beech hone chahiye":                      {"Location lat must be between -90 and 90 and lng between -180 and 180", "Location के lat -90 से 90 और lng -180 से 180 के बीच होने चाहिए", "位置 lat 须在 -90 到 90 之间，lng 须在 -180 到 180 之间"},
	"contact ka naam zaroori hai":                                                              {"A contact name is required", "Contact का नाम ज़रूरी है", "联系人姓名必填"},
	"contact ka phone desh-code ke saath sirf ank me hona chahiye (7–15 ank)":                  {"The contact phone must be digits only with country code (7–15 digits)", "Contact का phone देश-कोड के साथ सिर्फ़ अंक में होना चाहिए (7–15 अंक)", "联系人电话须为带国家代码的纯数字（7–15 位）"},
	"sticker_url sahi http/https public pata hona chahiye":                                     {"sticker_url must be a valid public http/https address", "sticker_url सही http/https सार्वजनिक पता होना चाहिए", "sticker_url 须为有效的公开 http/https 地址"},
	"status ka text zaroori hai":                                                               {"Status text is required", "Status का text ज़रूरी है", "状态文本必填"},
	"status type text, image ya video hona chahiye":                                            {"Status type must be text, image or video", "Status type text, image या video होना चाहिए", "状态类型须为 text、image 或 video"},
	"status ka media_url sahi http/https public pata hona chahiye":                             {"The status media_url must be a valid public http/https address", "Status का media_url सही http/https सार्वजनिक पता होना चाहिए", "状态 media_url 须为有效的公开 http/https 地址"},
	"media sirf kind text ke saath chalega":                                                    {"Media only works with kind text", "Media सिर्फ़ kind text के साथ चलेगा", "媒体只能与 kind text 一起使用"},
	"name_image sirf kind text ke saath chalega":                                               {"name_image only works with kind text", "name_image सिर्फ़ kind text के साथ चलेगा", "name_image 只能与 kind text 一起使用"},
	"language_messages me sirf en, hi, zh bhasha ho sakti hai":                                 {"language_messages can only contain en, hi and zh", "language_messages में सिर्फ़ en, hi, zh भाषा हो सकती है", "language_messages 只能包含 en、hi、zh"},
	"language_messages ka har message khali nahi hona chahiye":                                 {"Every language_messages message must not be empty", "language_messages का हर message खाली नहीं होना चाहिए", "language_messages 中的每条消息不能为空"},
	"segment_label 64 akshar se bada nahi ho sakta":                                            {"segment_label cannot be longer than 64 characters", "segment_label 64 अक्षर से बड़ा नहीं हो सकता", "segment_label 不能超过 64 个字符"},
	"repeat every daily, weekly ya monthly hona chahiye":                                       {"repeat every must be daily, weekly or monthly", "repeat every daily, weekly या monthly होना चाहिए", "repeat every 须为 daily、weekly 或 monthly"},
	"repeat ka time HH:MM roop me hona chahiye":                                                {"The repeat time must be in HH:MM form", "Repeat का time HH:MM रूप में होना चाहिए", "repeat 时间须为 HH:MM 格式"},
	"repeat ka timezone sahi nahi hai":                                                         {"The repeat timezone is not valid", "Repeat का timezone सही नहीं है", "repeat 时区不正确"},
	"followup me zyada se zyada 10 kadam ho sakte hain":                                        {"A followup can have at most 10 steps", "Followup में ज़्यादा से ज़्यादा 10 कदम हो सकते हैं", "跟进最多可有 10 步"},
	"followup ke messages after_days ke barabar ya kam hone chahiye":                           {"Followup messages must be equal to or fewer than after_days", "Followup के messages after_days के बराबर या कम होने चाहिए", "跟进消息数量须等于或少于 after_days"},
	"followup ke after_days 1 se 365 ke beech badhte kram me hone chahiye":                     {"Followup after_days must be in increasing order between 1 and 365", "Followup के after_days 1 से 365 के बीच बढ़ते क्रम में होने चाहिए", "跟进 after_days 须在 1 到 365 之间递增"},
	"followup ka har message khali nahi hona chahiye":                                          {"Every followup message must not be empty", "Followup का हर message खाली नहीं होना चाहिए", "每条跟进消息不能为空"},
	"followup ke liye after_days zaroori hai":                                                  {"after_days is required for a followup", "Followup के लिए after_days ज़रूरी है", "跟进需要 after_days"},
	"ab_test ke liye kam se kam 2 message template chahiye":                                    {"ab_test needs at least 2 message templates", "ab_test के लिए कम से कम 2 message template चाहिए", "ab_test 需要至少 2 个消息模板"},
	"ab_test language_messages ya sequence ke saath nahi chalega":                              {"ab_test does not work with language_messages or a sequence", "ab_test language_messages या sequence के साथ नहीं चलेगा", "ab_test 不能与 language_messages 或 sequence 一起使用"},
	"preset ka naam 80 akshar se bada nahi ho sakta":                                           {"A preset name cannot be longer than 80 characters", "Preset का नाम 80 अक्षर से बड़ा नहीं हो सकता", "预设名称不能超过 80 个字符"},
	"preset ka naam zaroori hai aur 80 akshar se bada nahi ho sakta":                           {"A preset name is required and cannot be longer than 80 characters", "Preset का नाम ज़रूरी है और 80 अक्षर से बड़ा नहीं हो सकता", "预设名称必填且不能超过 80 个字符"},
	"recipient_limit_days aur recipient_limit_count dono saath dene honge":                     {"recipient_limit_days and recipient_limit_count must be given together", "recipient_limit_days और recipient_limit_count दोनों साथ देने होंगे", "recipient_limit_days 与 recipient_limit_count 须同时提供"},
	"recipient_limit_days 1 se 365 aur recipient_limit_count 1 se 10000 ke beech hona chahiye": {"recipient_limit_days must be between 1 and 365 and recipient_limit_count between 1 and 10000", "recipient_limit_days 1 से 365 और recipient_limit_count 1 से 10000 के बीच होना चाहिए", "recipient_limit_days 须在 1 到 365 之间，recipient_limit_count 须在 1 到 10000 之间"},
	"batch copy nahi ban payi":                                                                 {"Could not create the batch copy. Nothing was changed. Submit it again.", "बैच copy नहीं बन पाई", "无法创建批次副本"},
	"batch is sthiti me approve nahi ho sakta":                                                 {"The batch cannot be approved in this state", "बैच इस स्थिति में approve नहीं हो सकता", "批次在当前状态下无法批准"},
	"batch is sthiti me badla nahi ja sakta":                                                   {"The batch cannot be changed in this state", "बैच इस स्थिति में बदला नहीं जा सकता", "批次在当前状态下无法更改"},
	"batch badlav nahi ho paya":                                                                {"Could not make the batch change. Try once more. If it keeps failing, contact support.", "बैच बदलाव नहीं हो पाया", "无法更改批次"},
	"batch preset suchi nahi mil payi":                                                         {"Could not load the batch preset list. Refresh the page to retry. If it still fails, the server may be down.", "बैच preset सूची नहीं मिल पाई", "无法加载批次预设列表"},
	"batch preset save nahi ho paya":                                                           {"Could not save the batch preset. Nothing was changed. Submit it again.", "बैच preset save नहीं हो पाया", "无法保存批次预设"},
	"batch preset nahi hat paya":                                                               {"Could not remove the batch preset. Nothing was changed. Submit it again.", "बैच preset नहीं हट पाया", "无法删除批次预设"},
	"link nahi khul paya":                                                                      {"Could not open the link. Try once more. If it keeps failing, contact support.", "Link नहीं खुल पाया", "无法打开链接"},
	"poll ke option me {{var}} nahi chalega":                                                   {"Poll options cannot contain {{var}}", "Poll के option में {{var}} नहीं चलेगा", "投票选项中不能使用 {{var}}"},
	"location ke lat aur lng dono zaroori hain":                                                {"Both location lat and lng are required", "Location के lat और lng दोनों ज़रूरी हैं", "位置的 lat 和 lng 均为必填"},
	"name_image sequence ke saath nahi chalega":                                                {"name_image does not work with a sequence", "name_image sequence के साथ नहीं चलेगा", "name_image 不能与 sequence 一起使用"},
	"media sequence ke saath nahi chalega — media kadam sequence me hi jodein":                 {"Media does not work with a sequence — add a media step inside the sequence", "Media sequence के साथ नहीं चलेगा — media कदम sequence में ही जोड़ें", "媒体不能与 sequence 一起使用 — 请在 sequence 中添加媒体步骤"},
	"language_messages sequence ke saath nahi chalega":                                         {"language_messages does not work with a sequence", "language_messages sequence के साथ नहीं चलेगा", "language_messages 不能与 sequence 一起使用"},
	"language_messages sirf kind text ya status ke saath chalega":                              {"language_messages only works with kind text or status", "language_messages सिर्फ़ kind text या status के साथ चलेगा", "language_messages 只能与 kind text 或 status 一起使用"},
	"group_mentions sirf kind text ya voice ke saath chalega":                                  {"group_mentions only works with kind text or voice", "group_mentions सिर्फ़ kind text या voice के साथ चलेगा", "group_mentions 只能与 kind text 或 voice 一起使用"},
	"repeat ka day 1 se 31 ke beech hona chahiye":                                              {"The repeat day must be between 1 and 31", "Repeat का day 1 से 31 के बीच होना चाहिए", "repeat 的 day 须在 1 到 31 之间"},
	"ab_test sirf kind text ke saath chalega":                                                  {"ab_test only works with kind text", "ab_test सिर्फ़ kind text के साथ चलेगा", "ab_test 只能与 kind text 一起使用"},
	"batch preset nahi mila":                                                                   {"Batch preset not found", "बैच preset नहीं मिला", "未找到批次预设"},
	"instance_ids PATCH se nahi badlega — rotation badalne ke liye naya batch banayein":        {"instance_ids cannot be changed with PATCH — create a new batch to change the rotation", "instance_ids PATCH से नहीं बदलेगा — rotation बदलने के लिए नया बैच बनाएँ", "instance_ids 无法通过 PATCH 更改 — 如需更改轮换号码，请新建批次"},
}

// scopedActions translates the action named in instance-scoped-key messages.
var scopedActions = map[string]errorText{
	"billing/plan dekhna":       {"viewing billing/plan", "बिलिंग/प्लान देखना", "查看账单/套餐"},
	"logout":                    {"logout", "लॉगआउट", "登出"},
	"webhook hatana":            {"removing the webhook", "वेबहुक हटाना", "删除 Webhook"},
	"webhook badalna":           {"changing the webhook", "वेबहुक बदलना", "更改 Webhook"},
	"api key suchi dekhna":      {"viewing the API key list", "API कुंजी सूची देखना", "查看 API 密钥列表"},
	"instance ka naam badalna":  {"renaming the instance", "इंस्टेंस का नाम बदलना", "重命名实例"},
	"instance disconnect karna": {"disconnecting the instance", "इंस्टेंस disconnect करना", "断开实例连接"},
	"instance restart karna":    {"restarting the instance", "इंस्टेंस restart करना", "重启实例"},
	"opt-out suchi dekhna":      {"viewing the opt-out list", "opt-out सूची देखना", "查看退订列表"},
	"opt-out suchi badalna":     {"changing the opt-out list", "opt-out सूची बदलना", "更改退订列表"},
	"batch preset dekhna":       {"viewing batch presets", "बैच preset देखना", "查看批次预设"},
	"batch preset badalna":      {"changing batch presets", "बैच preset बदलना", "更改批次预设"},
	"batch preset load karna":   {"loading a batch preset", "बैच preset load करना", "加载批次预设"},
}

var (
	reConnectedState = regexp.MustCompile(`^instance connected nahi hai \(sthiti: (.+)\) — pehle link/connect karein$`)
	reScoped         = regexp.MustCompile(`^instance-scoped key se (.+) nahi ho sakta — customer key use karein$`)
	reBillingCode    = regexp.MustCompile(`^(\[[a-z_]+\] )(.+)$`)
	reCheckpointWrap = regexp.MustCompile(`^(checkpoint file sahi nahi hai|instance connected/link-pending hai — checkpoint import se pehle use disconnect karein|ye session pehle se kisi doosre instance par bandha hai)( \(sthiti: .+\)|: .+)?$`)
	reLinkFail       = regexp.MustCompile(`^link fail ho gaya( \((.+)\), dobara link karein|: .+)$`)
	reStreamReplaced = regexp.MustCompile(`^stream-replaced: ye session kisi aur jagah se jud gaya hai,`)
	reMediaMB        = regexp.MustCompile(`^session: media (\d+) MB se bada hai$`)
	reMediaServer    = regexp.MustCompile(`^session: media download par server ne (\d+) diya$`)
	reEngineReady    = regexp.MustCompile(`^engine: instance .+ taiyaar nahi hai \(connected/logged-in nahi\)$`)
	reBandhiFail     = regexp.MustCompile(`^link ho gaya par pehchan slot me nahi bandhi: .+$`)
	reLogoutFail     = regexp.MustCompile(`^logout fail ho gaya: .+ — dobara logout ki koshish karein$`)
)

// pickLanguage chooses the language from the headers; English if none match.
func pickLanguage(r *http.Request) string {
	for _, header := range []string{r.Header.Get("X-WapiX-Language"), r.Header.Get("Accept-Language")} {
		for _, part := range strings.Split(header, ",") {
			tag := strings.ToLower(strings.TrimSpace(strings.Split(part, ";")[0]))
			switch {
			case strings.HasPrefix(tag, "hi"):
				return "hi"
			case strings.HasPrefix(tag, "zh"):
				return "zh"
			case strings.HasPrefix(tag, "en"):
				return "en"
			}
		}
	}
	return "en"
}

func (t errorText) pick(lang string) string {
	switch lang {
	case "hi":
		return t.hi
	case "zh":
		return t.zh
	default:
		return t.en
	}
}

// translateError ek sandesh ko chuni bhasha me badalta hai. Anjaan
// sandesh waisa hi rehta hai (andar ki detail bahar nahi jaani
// chahiye, par agar aa gayi ho to use chhupana iska kaam nahi).
func translateError(msg, lang string) string {
	if msg == "" {
		return msg
	}
	if t, ok := errorTranslations[msg]; ok {
		return t.pick(lang)
	}
	if m := reBillingCode.FindStringSubmatch(msg); m != nil {
		if t, ok := errorTranslations[m[2]]; ok {
			return m[1] + t.pick(lang)
		}
	}
	if m := reConnectedState.FindStringSubmatch(msg); m != nil {
		switch lang {
		case "hi":
			return "इंस्टेंस connected नहीं है (स्थिति: " + m[1] + ") — पहले लिंक/connect करें"
		case "zh":
			return "实例未连接（状态：" + m[1] + "）— 请先连接"
		default:
			return "Instance is not connected (state: " + m[1] + ") — link/connect it first"
		}
	}
	if m := reScoped.FindStringSubmatch(msg); m != nil {
		action := m[1]
		if t, ok := scopedActions[action]; ok {
			action = t.pick(lang)
		}
		switch lang {
		case "hi":
			return "इंस्टेंस-सीमित कुंजी से " + action + " नहीं हो सकता — ग्राहक कुंजी उपयोग करें"
		case "zh":
			return "实例范围密钥不能" + action + " — 请使用客户密钥"
		default:
			return "This cannot be done with an instance-scoped key (" + action + ") — use the customer key"
		}
	}
	if m := reCheckpointWrap.FindStringSubmatch(msg); m != nil {
		return errorTranslations[m[1]].pick(lang)
	}
	if reLinkFail.MatchString(msg) {
		switch lang {
		case "hi":
			return "लिंक विफल हो गया, दोबारा लिंक करें"
		case "zh":
			return "连接失败，请重新连接"
		default:
			return "Linking failed, please link again"
		}
	}
	if reStreamReplaced.MatchString(msg) {
		switch lang {
		case "hi":
			return "यह सेशन किसी और जगह से जुड़ गया है, इसलिए यहाँ कट गया।"
		case "zh":
			return "此会话已在其他地方连接，因此这里已断开。"
		default:
			return "This session connected from somewhere else, so it dropped here."
		}
	}
	if m := reMediaMB.FindStringSubmatch(msg); m != nil {
		switch lang {
		case "hi":
			return "मीडिया " + m[1] + " MB से बड़ा है"
		case "zh":
			return "媒体大于 " + m[1] + " MB"
		default:
			return "Media is larger than " + m[1] + " MB"
		}
	}
	if m := reMediaServer.FindStringSubmatch(msg); m != nil {
		switch lang {
		case "hi":
			return "मीडिया डाउनलोड पर सर्वर ने " + m[1] + " दिया"
		case "zh":
			return "媒体下载时服务器返回了 " + m[1]
		default:
			return "The server returned " + m[1] + " on media download"
		}
	}
	if reEngineReady.MatchString(msg) {
		switch lang {
		case "hi":
			return "इंस्टेंस तैयार नहीं है (connected/logged-in नहीं)"
		case "zh":
			return "实例未就绪（未连接/未登录）"
		default:
			return "Instance is not ready (not connected/logged in)"
		}
	}
	// Restriction ke saath juda khulne-samay wala hissa.
	for _, suffix := range []string{
		" — khulne ka samay WhatsApp ne nahi diya, dheere-dheere dobara koshish hogi",
		" — khulne ka samay pata nahi, dheere-dheere dobara koshish hogi",
	} {
		if strings.HasSuffix(msg, suffix) {
			base := translateError(strings.TrimSuffix(msg, suffix), lang)
			switch lang {
			case "hi":
				return base + " — खुलने का समय पता नहीं, धीरे-धीरे दोबारा कोशिश होगी"
			case "zh":
				return base + " — 解除时间未知，将逐步重试"
			default:
				return base + " — lift time unknown, will retry gradually"
			}
		}
	}
	if reBandhiFail.MatchString(msg) {
		switch lang {
		case "hi":
			return "लिंक हो गया, पर सेशन सहेजा नहीं गया। लॉगआउट करके दोबारा लिंक करें।"
		case "zh":
			return "已连接，但会话未能保存。请登出后重新连接。"
		default:
			return "Linked, but saving the session failed. Log out and link again."
		}
	}
	if reLogoutFail.MatchString(msg) {
		switch lang {
		case "hi":
			return "लॉगआउट विफल हो गया — दोबारा लॉगआउट की कोशिश करें"
		case "zh":
			return "退出登录失败 — 请重试退出"
		default:
			return "Logout failed — please try logging out again"
		}
	}
	// session: wale baaki fail karan — aage ka hissa anuvaad me
	// ho to wahi, warna aam sandesh.
	if strings.HasPrefix(msg, "session: ") {
		switch lang {
		case "hi":
			return "संदेश नहीं जा पाया — मीडिया/कनेक्शन की जाँच करके दोबारा कोशिश करें"
		case "zh":
			return "消息发送失败 — 请检查媒体/连接后重试"
		default:
			return "The message could not be sent — check the media/connection and try again"
		}
	}
	return msg
}

// responseRecorder jawab ko rok kar rakhta hai taaki error badla ja sake.
type responseRecorder struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (r *responseRecorder) Header() http.Header         { return r.header }
func (r *responseRecorder) WriteHeader(status int)      { r.status = status }
func (r *responseRecorder) Write(p []byte) (int, error) { return r.body.Write(p) }

// ErrorLanguage middleware: JSON jawab ke "error" aur "detail"
// hisse ko grahak ki bhasha me badalta hai. Baaki jawab waisa hi
// jaata hai. OpenAPI spec ko haath nahi lagta.
func ErrorLanguage(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Static file (dashboard/landing) ko rokna bekaar hai —
		// error sirf API aur JSON jawabon me aata hai.
		for _, ext := range []string{".js", ".css", ".html", ".png", ".jpg", ".svg", ".ico", ".woff", ".woff2", ".map"} {
			if strings.HasSuffix(r.URL.Path, ext) {
				next.ServeHTTP(w, r)
				return
			}
		}
		if r.URL.Path == "/api/v1/openapi.json" {
			next.ServeHTTP(w, r)
			return
		}
		// Backup file ko haath mat lagao — uske andar ke
		// error/detail field asal data hain, anuvaad se backup
		// bigad jayega (aur file badi bhi ho sakti hai).
		if r.URL.Path == "/api/v1/admin/backup" {
			next.ServeHTTP(w, r)
			return
		}
		rec := &responseRecorder{header: make(http.Header), status: http.StatusOK}
		next.ServeHTTP(rec, r)
		body := rec.body.Bytes()
		if strings.Contains(rec.header.Get("Content-Type"), "application/json") && len(body) > 0 {
			var data any
			if json.Unmarshal(body, &data) == nil {
				lang := pickLanguage(r)
				if changed := translateJSON(data, lang); changed {
					if out, err := json.Marshal(data); err == nil {
						body = append(out, '\n')
						rec.header.Set("Content-Language", lang)
					}
				}
			}
		}
		for k, vs := range rec.header {
			w.Header()[k] = vs
		}
		w.Header().Del("Content-Length")
		w.WriteHeader(rec.status)
		_, _ = w.Write(body)
	})
}

// translateJSON map/slice ke andar "error" aur "detail" wale string
// badalta hai. Grahak ka apna content (message text aadi) in
// chaabiyon me nahi aata, isliye surakshit hai.
func translateJSON(data any, lang string) bool {
	changed := false
	switch v := data.(type) {
	case map[string]any:
		for key, val := range v {
			if key == "error" || key == "detail" {
				if s, ok := val.(string); ok && s != "" {
					if translated := translateError(s, lang); translated != s {
						v[key] = translated
						changed = true
					}
					continue
				}
			}
			if translateJSON(val, lang) {
				changed = true
			}
		}
	case []any:
		for _, item := range v {
			if translateJSON(item, lang) {
				changed = true
			}
		}
	}
	return changed
}
