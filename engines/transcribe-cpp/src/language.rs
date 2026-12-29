use transcribe_cpp::Transcript;
use unicode_script::{Script, UnicodeScript};

fn matches_script(code: &str, script: Script) -> bool {
    match script {
        Script::Cyrillic => [
            "ba", "be", "bg", "kk", "ky", "mk", "mn", "ru", "sr", "tg", "tt", "uk", "uz",
        ]
        .contains(&code),
        Script::Latin => [
            "af", "az", "bs", "ca", "cs", "da", "de", "en", "es", "et", "fi", "fr", "hr", "hu",
            "id", "is", "it", "ku", "lt", "lv", "ms", "nl", "no", "pl", "pt", "ro", "sk", "sl",
            "sq", "sr", "sv", "sw", "tk", "tl", "tr", "uz", "vi",
        ]
        .contains(&code),
        Script::Arabic => matches!(code, "ar" | "fa" | "ur" | "ku"),
        Script::Han => matches!(code, "zh" | "yue" | "ja"),
        Script::Hiragana | Script::Katakana => code == "ja",
        Script::Hangul => code == "ko",
        Script::Greek => code == "el",
        Script::Hebrew => code == "he",
        Script::Georgian => code == "ka",
        Script::Armenian => code == "hy",
        Script::Devanagari => matches!(code, "hi" | "mr" | "ne"),
        Script::Bengali => matches!(code, "bn" | "as"),
        Script::Ethiopic => code == "am",
        Script::Gujarati => code == "gu",
        Script::Gurmukhi => code == "pa",
        Script::Kannada => code == "kn",
        Script::Khmer => code == "km",
        Script::Lao => code == "lo",
        Script::Malayalam => code == "ml",
        Script::Myanmar => code == "my",
        Script::Oriya => code == "or",
        Script::Sinhala => code == "si",
        Script::Tamil => code == "ta",
        Script::Telugu => code == "te",
        Script::Thai => code == "th",
        _ => false,
    }
}

pub(super) fn language<'a>(allowed: &'a [String], result: &Transcript) -> &'a str {
    let mut counts = std::collections::HashMap::new();
    let mut count = |text: &str| {
        for letter in text.chars().filter(|c| c.is_alphabetic()) {
            *counts.entry(letter.script()).or_insert(0usize) += 1;
        }
    };
    if result.segments.iter().any(|s| !s.text.trim().is_empty()) {
        for segment in &result.segments {
            count(&segment.text);
        }
    } else {
        count(&result.text);
    }
    // max_by_key takes the last tie. Preserve the caller's order even on digits.
    allowed
        .iter()
        .rev()
        .max_by_key(|code| {
            counts
                .iter()
                .filter(|(script, _)| matches_script(code, **script))
                .map(|(_, n)| n)
                .sum::<usize>()
        })
        .expect("the SDK requires at least one allowed language")
}

#[cfg(test)]
mod tests {
    use super::*;
    use transcribe_cpp::Segment;

    #[test]
    fn counts_letters_across_segments_without_double_counting_the_summary() {
        let result = Transcript {
            text: "aaa".into(),
            segments: ["123 AA", "\u{410}\u{411}\u{412}!"]
                .map(|s| Segment {
                    text: s.into(),
                    ..Default::default()
                })
                .into(),
            ..Default::default()
        };
        assert_eq!(language(&["en".into(), "ru".into()], &result), "ru");
        assert_eq!(language(&["en".into()], &result), "en");
    }

    #[test]
    fn first_match_wins_shared_scripts_ties_and_non_letters() {
        for (text, expected) in [
            ("English", "fr"),
            ("A\u{410}", "ru"),
            ("3.14", "ru"),
            ("\u{3b1}\u{3b2}", "el"),
        ] {
            let result = Transcript {
                text: text.into(),
                ..Default::default()
            };
            assert_eq!(
                language(
                    &["ru".into(), "fr".into(), "en".into(), "el".into()],
                    &result
                ),
                expected
            );
        }
    }
}
