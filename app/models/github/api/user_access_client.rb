require "json"

module GitHub
  module API
    # Lightweight, concurrent GitHub REST reader for User::Access. Bypasses Sawyer::Resource
    # object allocation while reusing Octokit's Faraday error middleware for identical exceptions.
    class UserAccessClient
      ENDPOINT = "https://api.github.com"
      MEDIA_TYPE = "application/vnd.github+json"
      PAGE_SIZE = 100
      MAX_CONCURRENCY = 6
      MAX_SPECULATIVE_PAGES = 4
      LAST_PAGE_LINK = /[?&]page=(\d+)[^>]*>;\s*rel="last"/
      NEXT_PAGE_LINK = /[?&]page=(\d+)[^>]*>;\s*rel="next"/

      def initialize(access_token)
        @access_token = access_token
      end

      def installation_ids(app_id:)
        pages = [ 1 ]
        ids = []
        while pages.any?
          results = run_concurrently(pages) { |page| get_page("user/installations", page:) }
          results.each do |body, _link|
            body.fetch("installations").each do |installation|
              ids << installation.fetch("id") if installation["app_id"] == app_id
            end
          end
          pages = following_pages(pages.last, results.map(&:last))
        end
        ids.uniq
      end

      def repository_ids(installations_with_page_hints)
        tasks = initial_repository_tasks(installations_with_page_hints)
        collect_repository_ids(run_concurrently(tasks) { |task| fetch_repository_page(task) })
      end

      def organization_membership(org_login, user_login)
        GitHub::API.unless_denied do
          data = get_page("orgs/#{org_login}/memberships/#{user_login}", paginate: false).first
          parse_membership(data)
        end
      end

      def organization_memberships(installations, user_login)
        return {} if installations.empty?

        entries = run_concurrently(installations) do |installation|
          [ installation.id, organization_membership(installation.account.login, user_login) ]
        end
        entries.to_h
      end

      # Fetches repository IDs and organization memberships together in one concurrent batch.
      def repositories_and_memberships(installations_with_page_hints, org_installations, user_login:)
        tasks = initial_repository_tasks(installations_with_page_hints).map { |task| [ :repo, task ] }
        tasks.concat(org_installations.map { |installation| [ :membership, installation ] })
        return [ [], {} ] if tasks.empty?

        results = run_concurrently(tasks) do |kind, payload|
          if kind == :repo
            [ :repo, fetch_repository_page(payload) ]
          else
            [ :membership, [ payload.id, organization_membership(payload.account.login, user_login) ] ]
          end
        end

        repo_results = results.filter_map { |kind, value| value if kind == :repo }
        memberships = results.filter_map { |kind, value| value if kind == :membership }.to_h

        [ collect_repository_ids(repo_results), memberships ]
      end

      private

      def initial_repository_tasks(installations_with_page_hints)
        installations_with_page_hints.flat_map do |installation_id, expected_pages|
          pages = expected_pages.clamp(1, MAX_SPECULATIVE_PAGES)
          (1..pages).map { |page| { installation_id:, page: } }
        end
      end

      def collect_repository_ids(results)
        ids = []
        while results.any?
          results.each { |result| ids.concat(result[:ids]) }
          tasks = results.group_by { it[:installation_id] }.flat_map do |installation_id, batch|
            pages = following_pages(batch.last[:page], batch.map { it[:link] })
            pages.map { |page| { installation_id:, page: } }
          end
          results = run_concurrently(tasks) { |task| fetch_repository_page(task) }
        end
        ids.uniq
      end

      def fetch_repository_page(task)
        data, link = GitHub::API.unless_denied do
          get_page("user/installations/#{task[:installation_id]}/repositories", page: task[:page])
        end
        ids = data ? data.fetch("repositories").map { |repo| repo.fetch("id") } : []
        task.merge(link:, ids:)
      end

      def get_page(path, page: 1, paginate: true)
        params = {}
        if paginate
          params[:per_page] = PAGE_SIZE
          params[:page] = page if page > 1
        end

        response = connection.get(path, params)
        [ JSON.parse(response.body), response.headers["link"] ]
      end

      def parse_membership(data)
        return unless data

        {
          state: data["state"],
          role: data["role"],
          organization_id: data.dig("organization", "id")
        }
      end

      # Batches are in page order. A last link lets us fetch the rest concurrently.
      # Otherwise follow next from the furthest page we already requested.
      def following_pages(through, links)
        last_page = links.map { |link| link.to_s[LAST_PAGE_LINK, 1].to_i }.max
        return ((through + 1)..last_page).to_a if last_page > through

        next_page = links.last.to_s[NEXT_PAGE_LINK, 1].to_i
        next_page > through ? [ next_page ] : []
      end

      def connection
        Faraday.new(url: ENDPOINT, request: API.connection_options[:request]) do |faraday|
          faraday.headers["Accept"] = MEDIA_TYPE
          faraday.headers["Authorization"] = "token #{@access_token}"
          faraday.headers["User-Agent"] = USER_AGENT
          faraday.use Octokit::Response::RaiseError
        end
      end

      def run_concurrently(items, &block)
        return [] if items.empty?
        return [ yield(items.first) ] if items.size == 1

        queue = Queue.new
        items.each_with_index { |item, index| queue << [ item, index ] }
        results = Array.new(items.size)
        error = nil
        mutex = Mutex.new

        worker_count = [ items.size, MAX_CONCURRENCY ].min
        threads = Array.new(worker_count) do
          Thread.new do
            while (entry = queue.pop(true) rescue nil)
              break if mutex.synchronize { error }

              item, index = entry
              begin
                results[index] = block.call(item)
              rescue StandardError => e
                mutex.synchronize { error ||= e }
                break
              end
            end
          end
        end

        threads.each(&:join)
        raise error if error

        results
      end
    end
  end
end
