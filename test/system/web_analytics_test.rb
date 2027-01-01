require "application_system_test_case"

class WebAnalyticsSystemTest < ApplicationSystemTestCase
  test "the SDK sends only cookieless page events for completed public visits" do
    with_browser_capture do
      page.execute_script("Turbo.visit('/?ref=github-outreach&token=private#example')")
      assert_current_path root_path, ignore_query: true
      assert_events "$pageview"
      home = events.first.fetch("properties")
      assert_equal "https://www.commitkin.com/", home.fetch("$current_url")
      assert_equal "github.com", home.fetch("$referring_domain")
      assert_equal "github-outreach", home.fetch("utm_campaign")
      assert_equal "$posthog_cookieless", home.fetch("distinct_id")
      assert home.fetch("$cookieless_mode")
      assert_not home.fetch("$process_person_profile")
      assert_equal "www.commitkin.com", home.fetch("$host")
      assert_equal page.evaluate_script("navigator.userAgent"), home.fetch("$raw_user_agent")
      assert_equal "synthetic", home.fetch("token")
      assert_equal %w[$cookieless_mode $current_url $host $pathname $process_person_profile $raw_user_agent $referrer
        $referring_domain distinct_id token utm_campaign utm_source].sort, home.keys.sort

      within("footer") { click_link "Findings" }
      assert_current_path findings_path
      assert_events "$pageview", "$pageleave", "$pageview"
      assert_equal %w[/ / /findings], events.map { it.dig("properties", "$pathname") }
      assert_not events.last.fetch("properties").key?("$referrer")
      page.go_back
      assert_selector ".compatibility-home__lead"
      assert_events "$pageview", "$pageleave", "$pageview", "$pageleave", "$pageview"
      within("footer") { click_link "Privacy" }
      assert_current_path privacy_path
      assert_events "$pageview", "$pageleave", "$pageview", "$pageleave", "$pageview", "$pageleave"
      assert_not_includes events.to_json, "private"
      assert_empty page.evaluate_script("[...Object.keys(localStorage), ...Object.keys(sessionStorage)].filter(k => /posthog|synthetic/i.test(k))")
      assert_no_match(/posthog|synthetic/i, page.evaluate_script("document.cookie"))
    end
  end

  test "changing CLI topics sends no extra events and device login is excluded" do
    with_browser_capture do
      within("footer") { click_link "CLI" }
      assert_selector "#agent-setup"
      assert_events "$pageview"
      assert_equal "https://app.commitkin.com/cli", events.first.dig("properties", "$current_url")
      click_link I18n.t("cli.show.topics.agents")
      assert_selector "#install-skills:target"
      click_link I18n.t("cli.show.topics.setup")
      assert_selector "#start:target"
      page.go_back
      assert_current_path %r{/cli#install-skills\z}, url: true
      assert_selector '.cli-topics a[href="#install-skills"][aria-current=location]'
      assert_no_selector "html[aria-busy=true], html[data-turbo-preview]", visible: :all
      page.go_back
      assert_current_path %r{/cli\z}, url: true
      assert_selector '.cli-topics a[href="#start"][aria-current=location]'
      assert_no_selector "html[aria-busy=true], html[data-turbo-preview]", visible: :all
      page.go_forward
      assert_current_path %r{/cli#install-skills\z}, url: true
      assert_selector '.cli-topics a[href="#install-skills"][aria-current=location]'
      assert_no_selector "html[aria-busy=true], html[data-turbo-preview]", visible: :all
      assert_events "$pageview"
      click_link I18n.t("cli.show.topics.setup")
      assert_selector "#start:target"
      click_link I18n.t("cli.setup.enter")
      assert_current_path new_session_path
      assert_events "$pageview", "$pageleave"
      assert_equal [ "/cli", "/cli" ], events.map { it.dig("properties", "$pathname") }
    end
  end

  test "an SDK still loading on navigation preserves landing attribution, order and timestamps" do
    with_delayed_sdk do
      page.execute_script("Turbo.visit('/?ref=github-outreach')")
      assert_selector "html[data-sdk-loading]", visible: :all
      within("footer") { click_link "Findings" }
      assert_current_path findings_path
      assert_no_selector "html[aria-busy=true]", visible: :all
      released = page.evaluate_script("Date.now()")
      page.execute_script("window.releaseSDK()")
      assert_events "$pageview", "$pageleave", "$pageview"
      assert_equal %w[/ / /findings], events.map { it.dig("properties", "$pathname") }
      assert_equal [ "github-outreach", "github-outreach", nil ], events.map { it.dig("properties", "utm_campaign") }
      times = events.map { Time.iso8601(it.fetch("timestamp")) }
      assert_equal times.sort, times
      assert_operator times.first, :<, times.last
      assert_operator times.last, :<=, Time.at(released / 1000r)
    end
  end

  %w[optOut pause].each do |flag|
    test "setting the #{flag} flag before SDK delivery discards pending visits" do
      with_delayed_sdk do
        find("header .site-header__logo").click
        assert_selector "html[data-sdk-loading]", visible: :all
        within("footer") { click_link "Findings" }
        assert_current_path findings_path
        page.execute_script("document.cookie = document.querySelector('meta[name=posthog]').dataset.#{flag} + '=1; path=/'")
        page.execute_script("window.releaseSDK()")
        assert_selector "html[data-sdk-ready]", visible: :all
        assert_empty page.evaluate_script("window.captures")
      end
    end
  end

  test "a decline in another tab blocks outgoing events and cached restorations" do
    with_browser_capture do
      find("header .site-header__logo").click
      assert_events "$pageview"
      page.execute_script("document.cookie = document.querySelector('meta[name=posthog]').dataset.optOut + '=1; path=/'")
      within("footer") { click_link "Privacy" }
      assert_current_path privacy_path
      page.go_back
      assert_selector ".compatibility-home__lead"
      assert_events "$pageview"
    end
  end

  test "blocked delivery leaves navigation and daily counters working" do
    with_browser_capture do
      page.execute_script("navigator.sendBeacon = () => false")
      find("header .site-header__logo").click
      assert_selector ".compatibility-home__lead"
      within("footer") { click_link "Findings" }
      assert_current_path findings_path
      assert_equal 1, AnalyticsCounter.where(metric: "homepage_viewed").sum(:total)
    end
  end

  private

  def with_delayed_sdk(&block)
    asset = Rails.application.assets.load_path.find("posthog-js.js")
    delayed = <<~JS
      document.documentElement.dataset.sdkLoading = "true"
      await new Promise(resolve => { window.releaseSDK = resolve })
      #{asset.compiled_content}
      setTimeout(() => document.documentElement.dataset.sdkReady = "true", 0)
    JS
    # Use a separate browser cache for the delayed module.
    Capybara.using_session(:delayed_sdk) do
      asset.stub(:compiled_content, delayed) { with_browser_capture(&block) }
    end
  end

  def with_browser_capture
    Rails.configuration.x.stub(:posthog_project_token, "synthetic") do
      Rails.configuration.x.stub(:posthog_ingestion_host, "https://capture.example") do
        visit privacy_path
        page.execute_script(<<~JS)
          // The SDK drops Selenium events. Simulate a regular visitor only on this local page.
          Object.defineProperty(navigator, "webdriver", { value: false })
          window.captures = []
          navigator.sendBeacon = (url, body) => {
            const capture = { url }
            window.captures.push(capture)
            const stream = body.stream().pipeThrough(new DecompressionStream("gzip"))
            new Response(stream).json().then(data => {
              capture.data = data
              document.documentElement.dataset.beacons = window.captures.filter(item => item.data).length
            })
            return true
          }
        JS
        yield
      end
    end
  end

  def events
    page.evaluate_script("window.captures.flatMap(capture => capture.data.batch)")
  end

  def assert_events(*names)
    assert_selector "html[data-beacons='#{names.length}']", visible: :all
    assert_equal [ "https://capture.example/e/" ], page.evaluate_script("window.captures.map(c => c.url)").uniq
    assert_equal names, events.pluck("event")
  end
end
